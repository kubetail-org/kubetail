// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//! Host↔Local Server IPC endpoint. Two responsibilities:
//!   1. **Addressing.** [`Endpoint::pick`] — a per-instance UDS path (Unix) or
//!      `\\.\pipe\` name (Windows), picked *before* spawn and passed via
//!      `--socket`, so the Local Server never negotiates where to listen. Pure,
//!      I/O-free value.
//!   2. **Dialing.** [`Target::connect`] / [`Target::connect_with_budget`] —
//!      capped-backoff retry, returning a [`Stream`] hyper consumes identically
//!      on both platforms, and only after the peer answering it proves to be
//!      the Local Server we spawned and its challenge is answered.
//!
//! "ipc", not "socket" — the latter would exclude Windows named pipes.

use std::path::Path;
#[cfg(unix)]
use std::path::PathBuf;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::Duration;

// tokio's clock (virtual under tokio::time::pause) so the budget/backoff is
// testable without real sleeps.
use tokio::sync::watch;
use tokio::time::Instant;

use super::peer::peer_pid;
use crate::error::{AppError, Result};

/// Apple's `sun_path` cap (Linux allows 108); the tighter bound so a path that
/// fits on one Unix fits on all.
#[cfg(unix)]
const UNIX_SUN_PATH_MAX: usize = 104;

/// Per-process counter so two `pick` calls never collide on filename
/// (parallel test runs).
static COUNTER: AtomicU64 = AtomicU64::new(0);

/// Default connect-retry budget: covers Local Server startup with margin without
/// dragging out launch when it's never coming up.
pub const DEFAULT_CONNECT_BUDGET: Duration = Duration::from_secs(5);

/// Length of the challenge the Local Server writes on every connection
/// (`local-server/internal/lib/ipc/challenge.go`).
const CHALLENGE_LEN: usize = 32;

/// Initial retry delay, doubling up to [`MAX_RETRY_DELAY`].
const INITIAL_RETRY_DELAY: Duration = Duration::from_millis(50);
const MAX_RETRY_DELAY: Duration = Duration::from_millis(500);

/// UDS stream on Unix, named-pipe stream on Windows — one
/// `AsyncRead + AsyncWrite + Unpin` surface via [`interprocess`].
pub type Stream = interprocess::local_socket::tokio::Stream;

/// The address the Local Server listens on and the host dials.
#[derive(Clone, Debug)]
pub struct Endpoint(String);

impl Endpoint {
    /// Returns the address as the string the Local Server's `--socket` flag expects.
    pub fn as_arg(&self) -> &str {
        &self.0
    }

    /// Picks an unused per-instance address under `base` (ignored on Windows —
    /// pipes live in a flat `\\.\pipe\` namespace).
    #[cfg(unix)]
    pub fn pick(base: &Path) -> Result<Endpoint> {
        let n = COUNTER.fetch_add(1, Ordering::Relaxed);
        let pid = std::process::id();
        // `server-` is the prefix the Local Server sweeps a stale socket by
        // (local-server/internal/lib/ipc).
        let filename = format!("server-{pid}-{n}.sock");
        let path: PathBuf = base.join(&filename);

        let s = path
            .to_str()
            .ok_or_else(|| {
                AppError::Io(std::io::Error::new(
                    std::io::ErrorKind::InvalidInput,
                    "ipc endpoint path is not valid UTF-8",
                ))
            })?
            .to_owned();

        if s.len() >= UNIX_SUN_PATH_MAX {
            return Err(AppError::Io(std::io::Error::new(
                std::io::ErrorKind::InvalidInput,
                format!(
                    "ipc endpoint path is {} bytes; kernel limit is {} including the trailing NUL",
                    s.len(),
                    UNIX_SUN_PATH_MAX
                ),
            )));
        }

        Ok(Endpoint(s))
    }

    #[cfg(windows)]
    pub fn pick(_base: &Path) -> Result<Endpoint> {
        let n = COUNTER.fetch_add(1, Ordering::Relaxed);
        let pid = std::process::id();
        // The pipe namespace is the machine's, so the name says Kubetail
        // (local-server/internal/lib/ipc's `kubetail-local-server-<pid>`).
        Ok(Endpoint(format!(
            r"\\.\pipe\kubetail-local-server-{pid}-{n}"
        )))
    }

    /// Makes one attempt to connect, failing at once if the address cannot
    /// take a connection yet: the caller's retry loop does the waiting.
    #[cfg(unix)]
    async fn open(&self) -> std::io::Result<Stream> {
        use interprocess::local_socket::{traits::tokio::Stream as _, GenericFilePath, ToFsName};

        let name = self.0.as_str().to_fs_name::<GenericFilePath>()?;
        Stream::connect(name).await
    }

    /// Opens the pipe itself: `interprocess`'s connect waits out a busy pipe
    /// in an unbounded `WaitNamedPipeW` on a blocking worker, past any budget
    /// and past the dial that started it. A single `CreateFileW` returns
    /// `ERROR_PIPE_BUSY` to the retry loop instead.
    ///
    /// The server may identify the host but not impersonate it: whoever
    /// answers has not yet passed the peer check.
    #[cfg(windows)]
    async fn open(&self) -> std::io::Result<Stream> {
        use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};

        use interprocess::os::windows::named_pipe::local_socket::tokio::Stream as PipeStream;
        use windows_sys::Win32::Foundation::{GENERIC_READ, GENERIC_WRITE, INVALID_HANDLE_VALUE};
        use windows_sys::Win32::Storage::FileSystem::{
            CreateFileW, FILE_FLAG_OVERLAPPED, FILE_SHARE_READ, FILE_SHARE_WRITE, OPEN_EXISTING,
            SECURITY_IDENTIFICATION, SECURITY_SQOS_PRESENT,
        };
        use windows_sys::Win32::System::Pipes::GetNamedPipeInfo;

        let path: Vec<u16> = self.0.encode_utf16().chain(std::iter::once(0)).collect();
        // The access and sharing `interprocess` opens a duplex byte pipe
        // with; tokio needs `FILE_FLAG_OVERLAPPED`.
        // SAFETY: `path` is NUL-terminated and outlives the call; the
        // security attributes and template handle may be null.
        let raw = unsafe {
            CreateFileW(
                path.as_ptr(),
                GENERIC_READ | GENERIC_WRITE,
                FILE_SHARE_READ | FILE_SHARE_WRITE,
                std::ptr::null(),
                OPEN_EXISTING,
                FILE_FLAG_OVERLAPPED | SECURITY_SQOS_PRESENT | SECURITY_IDENTIFICATION,
                std::ptr::null_mut(),
            )
        };
        if raw == INVALID_HANDLE_VALUE {
            return Err(std::io::Error::last_os_error());
        }
        // SAFETY: `raw` was just opened, and nothing else owns it.
        let handle = unsafe { OwnedHandle::from_raw_handle(raw) };
        // The call `interprocess` makes first, made here while the handle is
        // still ours to close.
        let mut flags: u32 = 0;
        // SAFETY: the handle is live, `flags` outlives the call, and the
        // other out-params may be null.
        let inspected = unsafe {
            GetNamedPipeInfo(
                handle.as_raw_handle(),
                &mut flags,
                std::ptr::null_mut(),
                std::ptr::null_mut(),
                std::ptr::null_mut(),
            )
        };
        if inspected == 0 {
            // coverage:ignore-start needs Windows to refuse a pipe handle just opened
            return Err(std::io::Error::last_os_error());
            // coverage:ignore-stop
        }
        let stream = PipeStream::try_from(handle).map_err(|err| {
            // coverage:ignore-start needs Windows or tokio to refuse a pipe handle just opened
            // tokio owns the handle from before it registers it, and closes it
            // when that fails, yet `interprocess` hands it back too: closing
            // it again could close a handle Windows has since reused. The
            // returned handle is leaked instead. That leaks a live one only if
            // `interprocess`'s `GetNamedPipeInfo` fails where the same call
            // above passed.
            std::mem::forget(err.source);
            err.cause
                .unwrap_or_else(|| std::io::Error::other("cannot wrap the pipe handle"))
        })?;
        // coverage:ignore-stop
        // A stream built from a handle is otherwise flushed on drop by a
        // worker thread, which blocks until the Local Server has read everything
        // sent. `interprocess`'s own connect starts its streams flushed.
        stream.inner().assume_flushed();
        Ok(stream.into())
    }
}

/// Where the Local Server listens, and which process has to be answering there. The
/// two only ever travel together: an address without an expected pid is a dial
/// nobody checked, which is the hole this whole module closes.
#[derive(Clone, Debug)]
pub struct Target {
    endpoint: Endpoint,
    /// The running Local Server's pid, published by `ServerService::spawn` and
    /// cleared when the child exits. Read live at each dial: the Local Server is
    /// re-dialed after every gRPC loss and every subscription drop, so a value
    /// captured once would go stale.
    pid_rx: watch::Receiver<Option<u32>>,
}

impl Target {
    pub fn new(endpoint: Endpoint, pid_rx: watch::Receiver<Option<u32>>) -> Self {
        Self { endpoint, pid_rx }
    }

    /// A target expecting a pid that never changes. Tests only — production
    /// reads the channel `spawn` publishes on.
    #[cfg(test)]
    pub(crate) fn expecting(endpoint: Endpoint, pid: Option<u32>) -> Self {
        let (tx, rx) = watch::channel(pid);
        // A receiver keeps serving the last value after its sender is gone.
        drop(tx);
        Self::new(endpoint, rx)
    }

    /// The pid the Local Server must be serving under, right now. `None` means no
    /// Local Server is running: that refuses rather than skipping the check — there
    /// is nothing legitimate to connect to, and a pid the OS has since handed
    /// to someone else is precisely what must not pass.
    fn expected_pid(&self) -> Result<u32> {
        (*self.pid_rx.borrow()).ok_or_else(|| refused("no server is running"))
    }

    /// Dials with the default budget. The Local Server takes a few ms to bind after
    /// spawn, so expect at least one retry (see [`Target::connect_with_budget`]).
    pub async fn connect(&self) -> Result<Stream> {
        self.connect_with_budget(DEFAULT_CONNECT_BUDGET).await
    }

    /// Retries [`Endpoint::open`] with capped exponential backoff until the
    /// endpoint accepts or `budget` is exhausted, then refuses any peer that is
    /// not the expected process, then answers the Local Server's challenge within
    /// the same budget.
    ///
    /// Retryable ("not ready yet"): `NotFound` (Local Server hasn't bound) and
    /// `WouldBlock`/`ERROR_PIPE_BUSY` (all pipe instances busy). Anything else
    /// (e.g. access denied) surfaces immediately — it won't self-correct. On
    /// budget exhaustion the most recent error is returned verbatim so logs
    /// show *why*.
    ///
    /// A wrong peer is refused rather than retried: the address is taken, so
    /// retrying would only spend the budget waiting for a squatter to leave.
    pub async fn connect_with_budget(&self, budget: Duration) -> Result<Stream> {
        // Checked before dialing: with no Local Server there is nothing to wait for.
        self.expected_pid()?;

        let deadline = Instant::now() + budget;
        let mut delay = INITIAL_RETRY_DELAY;

        let last_err = loop {
            match self.endpoint.open().await {
                Ok(stream) => {
                    let mut stream = self.verify_peer(stream)?;
                    // The budget covers the challenge too: a Local Server that
                    // accepted but never answers must not hold the dial, or
                    // the gRPC lock it is under.
                    tokio::time::timeout_at(deadline, answer_challenge(&mut stream))
                        .await
                        .map_err(|_| {
                            std::io::Error::new(
                                std::io::ErrorKind::TimedOut,
                                "the server's challenge timed out",
                            )
                        })??;
                    return Ok(stream);
                }
                Err(err) => {
                    let retryable = matches!(
                        err.kind(),
                        std::io::ErrorKind::NotFound | std::io::ErrorKind::WouldBlock,
                    ) || is_pipe_busy(&err);
                    if !retryable || Instant::now() >= deadline {
                        break err;
                    }
                    // Cap each sleep at the remaining budget so we never overshoot.
                    let remaining = deadline.saturating_duration_since(Instant::now());
                    let sleep_for = delay.min(remaining);
                    tokio::time::sleep(sleep_for).await;
                    delay = (delay * 2).min(MAX_RETRY_DELAY);
                }
            }
        };

        Err(AppError::Io(last_err))
    }

    /// Refuses `stream` unless the process serving it is the expected pid,
    /// re-read now — the Local Server may have exited during the dial.
    ///
    /// Fails closed. A peer whose identity we cannot read is not an
    /// unusual-but-fine case; it is the case an attacker would arrange.
    fn verify_peer(&self, stream: Stream) -> Result<Stream> {
        let want = self.expected_pid()?;
        let got = peer_pid(&stream)?;
        if got != want {
            return Err(refused(format!("served by pid {got}, expected {want}")));
        }
        Ok(stream)
    }
}

/// Reads the challenge the Local Server writes on a new connection and echoes it,
/// before any other byte. The Local Server serves a connection only once its first
/// bytes echo the challenge, so requests another process queued on the socket
/// before it exec'd the host are never served.
async fn answer_challenge(stream: &mut Stream) -> Result<()> {
    use tokio::io::{AsyncReadExt, AsyncWriteExt};

    let mut challenge = [0u8; CHALLENGE_LEN];
    stream.read_exact(&mut challenge).await?;
    stream.write_all(&challenge).await?;
    Ok(())
}

/// Every instance of the named pipe is taken; the Local Server makes another
/// available as it accepts.
#[cfg(windows)]
fn is_pipe_busy(err: &std::io::Error) -> bool {
    use windows_sys::Win32::Foundation::ERROR_PIPE_BUSY;
    err.raw_os_error() == Some(ERROR_PIPE_BUSY as i32)
}

#[cfg(unix)]
fn is_pipe_busy(_err: &std::io::Error) -> bool {
    false
}

fn refused(detail: impl std::fmt::Display) -> AppError {
    AppError::Io(std::io::Error::new(
        std::io::ErrorKind::PermissionDenied,
        format!("refusing ipc peer: {detail}"),
    ))
}

/// Binds an [`interprocess`] listener at `path`. Shared with `peer.rs`, whose
/// tests need the same both-platforms-one-fixture shape (Unix UDS, Windows
/// named pipe) without cfg branches.
#[cfg(test)]
pub(crate) fn bind_listener(path: &str) -> interprocess::local_socket::tokio::Listener {
    use interprocess::local_socket::{GenericFilePath, ListenerOptions, ToFsName};
    let name = path.to_fs_name::<GenericFilePath>().expect("to_fs_name");
    ListenerOptions::new()
        .name(name)
        .create_tokio()
        .expect("bind listener")
}

/// The challenge a fake Local Server writes.
#[cfg(test)]
const TEST_CHALLENGE: [u8; CHALLENGE_LEN] = *b"a challenge of thirty-two bytes!";

/// Accepts the next connection on `listener` as the Local Server does: writes the
/// challenge and checks the echo.
#[cfg(test)]
pub(crate) async fn accept_host(listener: &interprocess::local_socket::tokio::Listener) -> Stream {
    use interprocess::local_socket::traits::tokio::Listener as _;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};

    let mut stream = listener.accept().await.expect("accept");
    stream
        .write_all(&TEST_CHALLENGE)
        .await
        .expect("write the challenge");
    let mut echo = [0u8; CHALLENGE_LEN];
    stream.read_exact(&mut echo).await.expect("read the echo");
    assert_eq!(echo, TEST_CHALLENGE, "the host echoes the challenge");
    stream
}

/// Removes a UDS socket file post-test. No-op on Windows where named pipes are
/// kernel objects (not files) that vanish on handle close.
#[cfg(test)]
pub(crate) fn cleanup_path(path: &str) {
    #[cfg(unix)]
    let _ = std::fs::remove_file(path);
    #[cfg(windows)]
    let _ = path; // silence unused-arg warning
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Targets `path`, expecting the listener the test process binds itself.
    fn ours(path: Endpoint) -> Target {
        Target::expecting(path, Some(std::process::id()))
    }

    /// On Unix, the picked path must live inside the directory we asked for —
    /// the host expects to be able to control runtime-directory placement
    /// (and its perms) and the Local Server must find the file there.
    #[cfg(unix)]
    #[test]
    fn pick_returns_path_under_base_dir_on_unix() {
        let base = std::env::temp_dir();
        let path = Endpoint::pick(&base).expect("pick should succeed under tmpdir");

        let chosen = Path::new(path.as_arg());
        assert!(
            chosen.starts_with(&base),
            "{chosen:?} should start with {base:?}"
        );
    }

    /// A path the Local Server could not be handed, or the kernel could not bind,
    /// is refused before anything listens.
    #[cfg(unix)]
    #[test]
    fn pick_refuses_a_path_that_cannot_be_an_address() {
        use std::os::unix::ffi::OsStrExt;

        let not_utf8 = Path::new(std::ffi::OsStr::from_bytes(b"/tmp/\xff"));
        let err = Endpoint::pick(not_utf8).unwrap_err();
        assert!(err.to_string().contains("not valid UTF-8"), "got: {err}");

        let too_long = std::env::temp_dir().join("x".repeat(UNIX_SUN_PATH_MAX));
        let err = Endpoint::pick(&too_long).unwrap_err();
        assert!(err.to_string().contains("kernel limit"), "got: {err}");
    }

    /// A socket left with nothing listening (a crashed Local Server's) is refused
    /// at once: unlike a missing one, waiting will not change it.
    #[cfg(unix)]
    #[tokio::test]
    async fn a_refused_dial_is_not_retried() {
        let path = Endpoint::pick(&std::env::temp_dir()).expect("pick");
        // Bound, never listening: a dropped listener would not do, since a
        // process another test spawns holds its descriptor until exec, and the
        // kernel accepts dials on it until then.
        let socket = tokio::net::UnixSocket::new_stream().unwrap();
        socket.bind(path.as_arg()).unwrap();

        let err = ours(path.clone())
            .connect_with_budget(Duration::from_secs(60))
            .await
            .unwrap_err();

        let refused =
            matches!(&err, AppError::Io(e) if e.kind() == std::io::ErrorKind::ConnectionRefused);
        assert!(refused, "got: {err}");
        cleanup_path(path.as_arg());
    }

    /// Two picks must never produce the same address — otherwise a second
    /// app instance (or a parallel test) could collide on the socket.
    #[cfg(unix)]
    #[test]
    fn pick_returns_unique_paths() {
        let base = std::env::temp_dir();
        let a = Endpoint::pick(&base).unwrap();
        let b = Endpoint::pick(&base).unwrap();
        assert_ne!(a.as_arg(), b.as_arg());
    }

    /// The socket is `server-<pid>-<n>.sock` in the runtime folder, the
    /// prefix the Local Server sweeps a stale one by; the runtime folder already
    /// says Kubetail.
    #[cfg(unix)]
    #[test]
    fn pick_names_the_socket_for_the_server() {
        let base = std::env::temp_dir();
        let path = Endpoint::pick(&base).expect("pick");
        let name = Path::new(path.as_arg())
            .file_name()
            .unwrap()
            .to_string_lossy()
            .into_owned();
        assert!(
            name.starts_with("server-") && name.ends_with(".sock"),
            "got {name}"
        );
    }

    /// The pipe namespace is the machine's, so the pipe's name says Kubetail.
    #[cfg(windows)]
    #[test]
    fn pick_names_the_pipe_for_the_server() {
        let path = Endpoint::pick(&std::env::temp_dir()).expect("pick");
        let arg = path.as_arg();
        assert!(
            arg.starts_with(r"\\.\pipe\kubetail-local-server-"),
            "got {arg}"
        );
    }

    /// macOS caps `sun_path` at 104 bytes; a path that overflows must be
    /// rejected at construction rather than producing an addr the kernel will
    /// truncate or reject at bind/connect time.
    #[cfg(target_os = "macos")]
    #[test]
    fn pick_rejects_paths_exceeding_sun_path_on_macos() {
        // Build a base that, combined with the filename, exceeds 104 bytes.
        // The filename alone is ~25–35 chars, so any base ≥ 80 bytes triggers
        // the guard regardless of the appended PID/counter.
        let long_base: PathBuf = PathBuf::from("/").join("a".repeat(120));
        let err = Endpoint::pick(&long_base).expect_err("overflowing path should be rejected");
        let msg = err.to_string();
        assert!(
            msg.contains("kernel limit"),
            "error should mention the kernel limit, got: {msg}"
        );
    }

    /// On Windows the address must be a `\\.\pipe\…` name — that is the only
    /// namespace the named-pipe APIs accept.
    #[cfg(windows)]
    #[test]
    fn pick_returns_pipe_path_on_windows() {
        let path = Endpoint::pick(Path::new("ignored")).expect("pick should succeed on windows");
        let arg = path.as_arg();
        assert!(arg.starts_with(r"\\.\pipe\"), "got: {arg}");
    }

    /// `as_arg` is the contract with the Local Server CLI: whatever bytes we
    /// constructed must come back out unmodified for the child process to
    /// bind on.
    #[test]
    fn as_arg_round_trips() {
        let base = std::env::temp_dir();
        let path = Endpoint::pick(&base).expect("pick should succeed");
        let a = path.as_arg().to_owned();
        // Calling twice yields the same string (no internal mutation).
        assert_eq!(path.as_arg(), a);
    }

    /// Happy path: if the Local Server is already listening when the host
    /// dials, `connect` returns a usable stream on the first attempt, once it
    /// has echoed the challenge as its first bytes.
    #[tokio::test]
    async fn connect_succeeds_against_a_listening_endpoint() {
        let path = Endpoint::pick(&std::env::temp_dir()).expect("pick");
        let listener = bind_listener(path.as_arg());
        let server = tokio::spawn(async move { accept_host(&listener).await });
        ours(path.clone())
            .connect_with_budget(Duration::from_secs(1))
            .await
            .expect("connect should succeed");
        server.await.expect("the challenge was echoed");
        cleanup_path(path.as_arg());
    }

    /// A Local Server that accepts but never writes its challenge fails the dial
    /// when the budget the retries started is spent, rather than holding it.
    #[tokio::test(start_paused = true)]
    async fn connect_gives_up_on_a_server_that_never_challenges() {
        use interprocess::local_socket::traits::tokio::Listener as _;

        let path = Endpoint::pick(&std::env::temp_dir()).expect("pick");
        let path_arg = path.as_arg().to_owned();
        let (accepted_tx, accepted_rx) = tokio::sync::oneshot::channel();
        // Bound late, so the retries spend part of the budget first.
        tokio::spawn(async move {
            tokio::time::sleep(Duration::from_millis(150)).await;
            let listener = bind_listener(&path_arg);
            let stream = listener.accept().await.expect("accept");
            // Handed to the test, which holds it open and silent.
            let _ = accepted_tx.send(stream);
        });

        let budget = Duration::from_secs(1);
        let started = Instant::now();
        let err = ours(path.clone())
            .connect_with_budget(budget)
            .await
            .expect_err("a server that writes no challenge cannot be answered");

        let timed_out = matches!(&err, AppError::Io(e) if e.kind() == std::io::ErrorKind::TimedOut);
        assert!(timed_out, "got: {err}");
        assert_eq!(
            Instant::now() - started,
            budget,
            "the retries and the challenge share one budget"
        );
        let _held = accepted_rx.await.expect("accepted");
        cleanup_path(path.as_arg());
    }

    /// A Local Server that closes the connection before its challenge is whole, as
    /// one that refused the host would, fails the dial rather than handing
    /// hyper a dead stream.
    #[tokio::test]
    async fn connect_fails_when_the_challenge_is_cut_short() {
        use tokio::io::AsyncWriteExt;

        let path = Endpoint::pick(&std::env::temp_dir()).expect("pick");
        let listener = bind_listener(path.as_arg());
        tokio::spawn(async move {
            use interprocess::local_socket::traits::tokio::Listener as _;
            let mut stream = listener.accept().await.expect("accept");
            let _ = stream.write_all(&TEST_CHALLENGE[..CHALLENGE_LEN / 2]).await;
        });

        let err = ours(path.clone())
            .connect_with_budget(Duration::from_secs(1))
            .await
            .expect_err("a cut-short challenge cannot be answered");

        assert!(matches!(err, AppError::Io(_)), "got: {err}");
        cleanup_path(path.as_arg());
    }

    /// The point of the whole exercise: a listener holding the address the
    /// host expects, but belonging to some other process, must be refused
    /// rather than handed back as the Local Server.
    #[tokio::test]
    async fn connect_refuses_a_peer_that_is_not_the_expected_process() {
        let path = Endpoint::pick(&std::env::temp_dir()).expect("pick");
        let _listener = bind_listener(path.as_arg());
        // Whatever process this is, it is not the one that bound the listener.
        let impostor = Target::expecting(path.clone(), Some(std::process::id().wrapping_add(1)));

        let err = impostor
            .connect_with_budget(Duration::from_millis(300))
            .await
            .expect_err("a listener that is not the Local Server must be refused");

        assert!(err.to_string().contains("refusing ipc peer"), "got: {err}");
        cleanup_path(path.as_arg());
    }

    /// After the Local Server exits there is no pid worth comparing against — the
    /// kernel may have handed the number to someone else. The dial is refused
    /// outright, and does not sit out the budget first.
    #[tokio::test(start_paused = true)]
    async fn connect_refuses_when_no_server_is_running() {
        let path = Endpoint::pick(&std::env::temp_dir()).expect("pick");
        let started = Instant::now();

        let err = Target::expecting(path, None)
            .connect_with_budget(Duration::from_secs(5))
            .await
            .expect_err("with no server there is nothing to connect to");

        assert!(err.to_string().contains("refusing ipc peer"), "got: {err}");
        assert_eq!(
            Instant::now(),
            started,
            "refusal must not wait out the budget"
        );
    }

    /// The Local Server may not be ready the instant `connect` is first polled
    /// — it spawns concurrently. `connect` must keep retrying until the
    /// listener comes up, within its budget. Driven on a paused clock: the
    /// endpoint appears at virtual 150ms while the dial retries, and tokio
    /// auto-advances virtual time between the parked timers. The clock resumes
    /// once the endpoint is bound: the handshake runs on real socket I/O,
    /// which a paused clock could outrun to the dial's deadline.
    #[tokio::test(start_paused = true)]
    async fn connect_retries_until_endpoint_appears() {
        let path = Endpoint::pick(&std::env::temp_dir()).expect("pick");
        let path_arg = path.as_arg().to_owned();
        let target = ours(path.clone());
        let dial = target.connect_with_budget(Duration::from_secs(2));

        let bind_later = async move {
            tokio::time::sleep(Duration::from_millis(150)).await;
            let listener = bind_listener(&path_arg);
            tokio::time::resume();
            accept_host(&listener).await;
        };

        let (stream, ()) = tokio::join!(dial, bind_later);
        assert!(
            stream.is_ok(),
            "expected connect to succeed; got {stream:?}"
        );
        cleanup_path(path.as_arg());
    }

    /// Creates an instance of the pipe at `path`, which may have up to
    /// `max_instances`. It is overlapped, so tokio can serve it.
    #[cfg(windows)]
    fn pipe_instance(path: &str, max_instances: u32) -> std::os::windows::io::OwnedHandle {
        use std::os::windows::io::{FromRawHandle, OwnedHandle};

        use windows_sys::Win32::Foundation::INVALID_HANDLE_VALUE;
        use windows_sys::Win32::Storage::FileSystem::{FILE_FLAG_OVERLAPPED, PIPE_ACCESS_DUPLEX};
        use windows_sys::Win32::System::Pipes::{CreateNamedPipeW, PIPE_TYPE_BYTE};

        let wide: Vec<u16> = path.encode_utf16().chain([0]).collect();
        // SAFETY: `wide` is NUL-terminated and outlives the call; the security
        // attributes may be null.
        let raw = unsafe {
            CreateNamedPipeW(
                wide.as_ptr(),
                PIPE_ACCESS_DUPLEX | FILE_FLAG_OVERLAPPED,
                PIPE_TYPE_BYTE,
                max_instances,
                0,
                0,
                0,
                std::ptr::null(),
            )
        };
        let created = std::io::Error::last_os_error();
        assert_ne!(raw, INVALID_HANDLE_VALUE, "{created}");
        // SAFETY: `raw` was just created, and nothing else owns it.
        unsafe { OwnedHandle::from_raw_handle(raw) }
    }

    /// Holds `held` until the sender is signalled or ten seconds pass on the
    /// wall clock, then drops it; the thread reports whether time ran out.
    ///
    /// A dial that waits on a pipe in a blocking worker stops the paused
    /// clock, so no tokio timer can end it. Dropping the pipe's handles does:
    /// the dial returns, and the test fails rather than hangs.
    #[cfg(windows)]
    fn watchdog<T: Send + 'static>(
        held: T,
    ) -> (std::sync::mpsc::Sender<()>, std::thread::JoinHandle<bool>) {
        let (release, released) = std::sync::mpsc::channel();
        let thread = std::thread::spawn(move || {
            let expired = released.recv_timeout(Duration::from_secs(10)).is_err();
            drop(held);
            expired
        });
        (release, thread)
    }

    /// A pipe whose every instance is taken is retried like one not yet
    /// bound, until the budget runs out and no longer. On a paused clock only
    /// the backoff spends time, so the busy error arrives at the deadline.
    /// The tokio timeout catches a dial stuck in an asynchronous wait.
    #[cfg(windows)]
    #[tokio::test(start_paused = true)]
    async fn a_dial_to_a_busy_pipe_fails_within_its_budget() {
        let path = Endpoint::pick(Path::new("ignored")).expect("pick");
        // One instance, taken: every later open finds the pipe busy.
        let server = pipe_instance(path.as_arg(), 1);
        let client = std::fs::OpenOptions::new()
            .read(true)
            .write(true)
            .open(path.as_arg())
            .expect("take the only instance");
        let (release, watchdog) = watchdog((client, server));

        let budget = Duration::from_millis(300);
        let started = Instant::now();
        let target = ours(path);
        let dial = target.connect_with_budget(budget);
        let result = tokio::time::timeout(Duration::from_secs(10), dial).await;
        let elapsed = started.elapsed();
        let _ = release.send(());

        assert!(
            !watchdog.join().expect("watchdog"),
            "the dial waited on the busy pipe"
        );
        let err = result
            .expect("the dial must not outlast its budget")
            .expect_err("a busy pipe cannot be dialed");
        let busy = matches!(&err, AppError::Io(e) if is_pipe_busy(e));
        assert!(busy, "got: {err}");
        // A timer fires on the next millisecond tick at or after its deadline.
        assert!(
            elapsed >= budget && elapsed <= budget + Duration::from_millis(1),
            "the dial should retry until its budget runs out, took {elapsed:?}"
        );
    }

    /// A busy pipe is retried, not given up on: once the Local Server offers
    /// another instance, the same dial connects and answers its challenge.
    /// On a live clock, since a paused one can jump to the dial's deadline
    /// while the handshake waits on the pipe.
    #[cfg(windows)]
    #[tokio::test]
    async fn a_dial_to_a_busy_pipe_connects_once_an_instance_is_free() {
        use std::future::Future;
        use std::os::windows::io::IntoRawHandle;
        use std::task::Poll;

        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::windows::named_pipe::NamedPipeServer;

        let path = Endpoint::pick(Path::new("ignored")).expect("pick");
        // Room for two instances, but the one there is taken: opens find the
        // pipe busy until the second is created.
        let _first = pipe_instance(path.as_arg(), 2);
        let _client = std::fs::OpenOptions::new()
            .read(true)
            .write(true)
            .open(path.as_arg())
            .expect("take the only instance");
        // One open, outside the code under test, which may wait on a busy pipe.
        let busy = std::fs::OpenOptions::new()
            .read(true)
            .write(true)
            .open(path.as_arg())
            .expect_err("the pipe is busy");
        assert!(is_pipe_busy(&busy), "got: {busy}");

        let target = ours(path.clone());
        let mut dial = std::pin::pin!(target.connect_with_budget(Duration::from_secs(5)));
        // The first poll spends the first open on the busy pipe and leaves
        // the dial waiting out its backoff.
        let parked = std::future::poll_fn(|cx| Poll::Ready(dial.as_mut().poll(cx).is_pending()));
        assert!(parked.await, "the dial should wait on a busy pipe");

        let instance = pipe_instance(path.as_arg(), 2);
        // SAFETY: the handle is overlapped, and the server takes sole
        // ownership of it.
        let mut server = unsafe { NamedPipeServer::from_raw_handle(instance.into_raw_handle()) }
            .expect("serve the new instance");
        // The new instance answers as the Local Server does (`accept_host`).
        let serve = async {
            server.connect().await?;
            server.write_all(&TEST_CHALLENGE).await?;
            let mut echo = [0u8; CHALLENGE_LEN];
            server.read_exact(&mut echo).await?;
            Ok::<_, std::io::Error>(echo)
        };
        let dial = async move {
            dial.await
                .map_err(|err| std::io::Error::other(err.to_string()))
        };
        // Either side failing ends both, and the whole exchange is bounded.
        let (_stream, echo) = tokio::time::timeout(Duration::from_secs(10), async {
            tokio::try_join!(dial, serve)
        })
        .await
        .expect("the dial and its challenge should finish")
        .expect("the dial should connect once an instance is free");
        assert_eq!(echo, TEST_CHALLENGE, "the host echoes the challenge");
    }

    /// Whoever answers the pipe, the Local Server or a squatter, learns who the
    /// host is but cannot act as the host: the dial grants identification
    /// alone, and the peer check runs only after it.
    #[cfg(windows)]
    #[tokio::test]
    async fn a_pipe_server_can_identify_but_not_impersonate_the_host() {
        use std::os::windows::io::AsRawHandle;

        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::windows::named_pipe::ServerOptions;
        use windows_sys::Win32::Foundation::{CloseHandle, HANDLE};
        use windows_sys::Win32::Security::{
            GetTokenInformation, RevertToSelf, SecurityIdentification, TokenImpersonationLevel,
            SECURITY_IMPERSONATION_LEVEL, TOKEN_QUERY,
        };
        use windows_sys::Win32::System::Pipes::ImpersonateNamedPipeClient;
        use windows_sys::Win32::System::Threading::{GetCurrentThread, OpenThreadToken};

        let path = Endpoint::pick(Path::new("ignored")).expect("pick");
        let mut server = ServerOptions::new()
            .first_pipe_instance(true)
            .create(path.as_arg())
            .expect("create pipe");
        let mut client = path.open().await.expect("open the pipe");
        server.connect().await.expect("accept the host");
        // A server can impersonate only a client it has read from.
        client.write_all(b"x").await.expect("write");
        server.read_exact(&mut [0u8; 1]).await.expect("read");

        // SAFETY: the pipe and token handles are live for each call, and the
        // out-params match their documented types. The thread reverts to its
        // own token before anything else runs on it.
        let level = unsafe {
            let impersonating = ImpersonateNamedPipeClient(server.as_raw_handle());
            assert_ne!(impersonating, 0, "{}", std::io::Error::last_os_error());
            let mut token: HANDLE = std::ptr::null_mut();
            let opened = OpenThreadToken(GetCurrentThread(), TOKEN_QUERY, 1, &mut token);
            let open_err = std::io::Error::last_os_error();
            RevertToSelf();
            assert_ne!(opened, 0, "{open_err}");

            let mut level: SECURITY_IMPERSONATION_LEVEL = 0;
            let mut len = 0u32;
            let read = GetTokenInformation(
                token,
                TokenImpersonationLevel,
                (&raw mut level).cast(),
                size_of::<SECURITY_IMPERSONATION_LEVEL>() as u32,
                &mut len,
            );
            let read_err = std::io::Error::last_os_error();
            CloseHandle(token);
            assert_ne!(read, 0, "{read_err}");
            level
        };
        assert_eq!(level, SecurityIdentification);
    }

    /// If nothing ever binds, `connect` must surface a transport error
    /// within the budget — not hang forever (would deadlock app startup).
    #[tokio::test]
    async fn connect_gives_up_after_budget() {
        let path = Endpoint::pick(&std::env::temp_dir()).expect("pick");
        let started = std::time::Instant::now();
        let err = ours(path.clone())
            .connect_with_budget(Duration::from_millis(300))
            .await
            .expect_err("no listener: connect should fail");
        let elapsed = started.elapsed();

        // Bounded above by budget + one extra backoff slice so we don't
        // tie the assertion to the exact retry cadence.
        assert!(
            elapsed < Duration::from_secs(2),
            "connect should fail near the budget, took {elapsed:?}"
        );
        assert!(matches!(err, AppError::Io(_)), "got: {err}");
    }
}
