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

//! The bundle's download. Its bytes are trusted only by the size and SHA-512
//! the verified manifest names; neither the server nor TLS is.

use aws_lc_rs::digest;

use super::manifest::{hex, Entry};

/// Why a download was refused.
#[derive(Debug, thiserror::Error)]
pub enum DownloadError {
    #[error("downloading the bundle: {0}")]
    Http(#[from] reqwest::Error),
    #[error("the bundle is over its signed size of {0} bytes")]
    TooLong(u64),
    #[error("the bundle is {got} bytes, not its signed {want}")]
    TooShort { got: usize, want: u64 },
    #[error("the bundle's SHA-512 is not the signed manifest's")]
    Hash,
}

/// Downloads the entry's bundle. It reads no more than the signed size,
/// whatever `Content-Length` says, refuses fewer bytes, and refuses a SHA-512
/// other than the signed one.
pub async fn download(client: &reqwest::Client, entry: &Entry) -> Result<Vec<u8>, DownloadError> {
    let size = usize::try_from(entry.size).map_err(|_| DownloadError::TooLong(entry.size))?;
    let mut response = client.get(&entry.url).send().await?.error_for_status()?;
    let mut bytes = Vec::with_capacity(size);
    while let Some(chunk) = response.chunk().await? {
        if chunk.len() > size - bytes.len() {
            return Err(DownloadError::TooLong(entry.size));
        }
        bytes.extend_from_slice(&chunk);
    }
    if bytes.len() != size {
        return Err(DownloadError::TooShort {
            got: bytes.len(),
            want: entry.size,
        });
    }
    if hex(digest::digest(&digest::SHA512, &bytes).as_ref()) != entry.sha512 {
        return Err(DownloadError::Hash);
    }
    Ok(bytes)
}

#[cfg(test)]
pub(crate) mod tests {
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    use super::*;

    /// A one-request-per-connection HTTP/1.1 server on 127.0.0.1 that answers
    /// each path with what `respond` writes after the request is read.
    pub async fn serve<F, Fut>(respond: F) -> String
    where
        F: Fn(String, tokio::net::TcpStream) -> Fut + Send + Sync + 'static,
        Fut: std::future::Future<Output = ()> + Send + 'static,
    {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let respond = std::sync::Arc::new(respond);
        tokio::spawn(async move {
            loop {
                let (mut stream, _) = listener.accept().await.unwrap();
                let respond = respond.clone();
                tokio::spawn(async move {
                    let mut request = Vec::new();
                    let mut buf = [0; 1024];
                    while !request.windows(4).any(|w| w == b"\r\n\r\n") {
                        let n = stream.read(&mut buf).await.unwrap();
                        assert_ne!(n, 0, "the client closed before its request ended");
                        request.extend_from_slice(&buf[..n]);
                    }
                    let line = String::from_utf8_lossy(&request).to_string();
                    let path = line.split(' ').nth(1).unwrap_or("").to_owned();
                    respond(path, stream).await;
                });
            }
        });
        base
    }

    /// Writes a 200 with the body and its `Content-Length`, then closes.
    pub async fn ok(mut stream: tokio::net::TcpStream, body: impl AsRef<[u8]>) {
        let body = body.as_ref();
        let head = format!(
            "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
            body.len()
        );
        let _ = stream.write_all(head.as_bytes()).await;
        let _ = stream.write_all(body).await;
    }

    /// Writes a 404, then closes.
    pub async fn not_found(mut stream: tokio::net::TcpStream) {
        let _ = stream
            .write_all(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
            .await;
    }

    /// The client the tests use: the app's, without the sandbox's proxy.
    pub fn client() -> reqwest::Client {
        super::super::client_builder("0.1.0")
            .no_proxy()
            .build()
            .unwrap()
    }

    fn entry(url: String, body: &[u8]) -> Entry {
        Entry {
            url,
            size: body.len() as u64,
            sha512: hex(digest::digest(&digest::SHA512, body).as_ref()),
            minisign_signature: String::new(),
        }
    }

    #[tokio::test]
    async fn a_bundle_of_the_signed_size_and_hash_downloads() {
        let base = serve(|_, stream| ok(stream, b"the bundle")).await;
        let bytes = download(&client(), &entry(format!("{base}/b"), b"the bundle"))
            .await
            .unwrap();
        assert_eq!(bytes, b"the bundle");
    }

    #[tokio::test]
    async fn update_refuses_bundle_whose_hash_differs_from_signed_manifest() {
        let base = serve(|_, stream| ok(stream, b"the bundlf")).await;
        let err = download(&client(), &entry(format!("{base}/b"), b"the bundle"))
            .await
            .unwrap_err();
        assert!(matches!(err, DownloadError::Hash), "got {err}");
    }

    #[tokio::test]
    async fn download_refuses_more_bytes_than_the_signed_size() {
        // A chunked body with no Content-Length, longer than the signed size,
        // and a connection that stays open: the download must fail once the
        // size is passed, without waiting for the rest.
        let base = serve(|_, mut stream| async move {
            let head = "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n";
            let _ = stream.write_all(head.as_bytes()).await;
            let _ = stream.write_all(b"6\r\nbundle\r\n").await;
            let _ = stream.write_all(b"6\r\nbundle\r\n").await;
            let _ = stream.flush().await;
            std::future::pending::<()>().await;
        })
        .await;
        let err = download(&client(), &entry(format!("{base}/b"), b"bundle!"))
            .await
            .unwrap_err();
        assert!(matches!(err, DownloadError::TooLong(7)), "got {err}");
    }

    #[tokio::test]
    async fn download_refuses_fewer_bytes_than_the_signed_size() {
        let base = serve(|_, stream| ok(stream, b"short")).await;
        let err = download(&client(), &entry(format!("{base}/b"), b"short, signed"))
            .await
            .unwrap_err();
        assert!(
            matches!(err, DownloadError::TooShort { got: 5, want: 13 }),
            "got {err}"
        );
    }

    #[tokio::test]
    async fn a_failed_response_is_refused() {
        let base = serve(|_, stream| not_found(stream)).await;
        let err = download(&client(), &entry(format!("{base}/b"), b"x"))
            .await
            .unwrap_err();
        assert!(matches!(err, DownloadError::Http(_)), "got {err}");
    }
}
