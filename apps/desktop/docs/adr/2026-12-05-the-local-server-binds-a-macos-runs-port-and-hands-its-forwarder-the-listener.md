---
title: The Local Server binds a macOS run's port and hands its forwarder the listener
date: 2026-12-05
scope: local-server
status: Accepted
amends:
  - [A sandboxed forwarder holds a loopback port on macOS](2026-09-28-a-sandboxed-forwarder-holds-a-loopback-port-on-macos.md)
---

# The Local Server binds a macOS run's port and hands its forwarder the listener

## Context

On macOS a run's forwarder listens on a port of the host's loopback. `Sandbox.Port` picked it by
binding port 0, reading the number and closing the listener; the forwarder bound that number again
once the run started. Any local process could take the port in between, and the forwarder then
exited 125 with `cannot listen on 127.0.0.1:<port>`, failing the user's command. The tests'
`freePort` helper had the same window, on Linux too, and was the likeliest next flake in the stress
run.

The port must be known before the run starts: it is written into the Seatbelt profile
(`relayRules`) and into the run's kubeconfig.

## Decision

On macOS `Sandbox.Port` binds `127.0.0.1:0` and answers the port with a duplicate of the bound
listener's descriptor, and never closes the port in between. The run's `Relay` carries the
listener as `Listener`. `Sandbox.Command` hands it to the forwarder on descriptor 4
(`listenerFD`, the slot after the lifeline's) and names it with `sandbox-init --listener 4` in
place of `--port`. The forwarder accepts on the inherited listener and binds nothing; it closes the
inherited descriptor, so the shell never holds it. The bash tool closes the Local Server's copy once the
command starts, or fails to start (`sandboxedRun.closeListener`).

Linux keeps `--port`: its forwarder binds a fixed port in the run's own network namespace, where no
other process can take it first.

## Alternatives considered

**The forwarder binds port 0 and reports the port back.** The port would be known only after the
run started, so the profile would have to allow every loopback port.

**Keep the window and retry on 125.** A retry hides the failure without closing the window, and a
command's own exit 125 would need telling apart from the forwarder's.

## Consequences

- No other process can take a run's port between the pick and the forwarder's accept.
- The Local Server holds a TCP listener from `Port` until the run's command starts. It never accepts on
  it, and the Local Server's own API stays off TCP.
- The Seatbelt profile is unchanged: `network-bind` and `network-inbound` on the run's port cover an
  inherited listener.
- A test that needs a forwarder listening takes a bound listener and passes it with `--listener`.
  Only the test of the `cannot listen` failure passes `--port`, on a port it holds open.
