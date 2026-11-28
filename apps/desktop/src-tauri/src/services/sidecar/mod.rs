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

mod graphql;
mod grpc;
mod ipc;
mod logs;
mod peer;
mod service;
#[cfg(test)]
pub mod testutil;

pub use graphql::GraphqlResponse;
#[cfg(test)]
pub use grpc::Identity;
pub use grpc::{alert_event_feed_frame, Alert, AlertEventFeedFrame, AuthState, OpenIncidentsState};
pub use service::SidecarService;
