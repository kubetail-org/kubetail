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

//! The dot on the macOS tray icon: a coloured layer over the status item's
//! button, so the logo stays a template image that matches the menu bar. Wiring
//! alone: it needs a real status bar, which no test has, so coverage ignores
//! this file. Which dot to show is decided in `dot.rs`.

use objc2::rc::Retained;
use objc2::MainThreadMarker;
use objc2_app_kit::{NSColor, NSStatusBarButton, NSStatusItem};
use objc2_core_foundation::{CGPoint, CGRect, CGSize};
use objc2_foundation::NSString;
use objc2_quartz_core::{CALayer, CATransaction};

use super::Dot;

/// The dot layer's name, by which a redraw finds the layer it added before.
const LAYER_NAME: &str = "kubetail-unread-dot";

/// The dot's diameter, and its inset from the button's top-right corner, in
/// points.
const DIAMETER: f64 = 6.0;
const INSET: f64 = 1.0;

/// Shows `dot` on `item`'s button, or hides it for none, and answers whether it
/// could. Runs on the main thread, where `TrayIcon::with_inner_tray_icon` calls
/// it.
pub fn show_dot(item: Option<Retained<NSStatusItem>>, dot: Option<Dot>) -> bool {
    let Some(mtm) = MainThreadMarker::new() else {
        tracing::error!("tray dot drawn off the main thread");
        return false;
    };
    let Some(button) = item.and_then(|item| item.button(mtm)) else {
        return false;
    };
    button.setWantsLayer(true);
    let Some(layer) = button.layer() else {
        return false;
    };

    // A layer animates each change by default; a badge snaps.
    CATransaction::begin();
    CATransaction::setDisableActions(true);
    place(&button, &dot_layer(&layer), dot);
    CATransaction::commit();
    true
}

/// Hides `dot_layer`, or places it on `button`'s top-right corner in `dot`'s
/// colour.
fn place(button: &NSStatusBarButton, dot_layer: &CALayer, dot: Option<Dot>) {
    let Some(dot) = dot else {
        dot_layer.setHidden(true);
        return;
    };
    // The button's width follows its image, so the frame is placed on each draw.
    let bounds = button.bounds();
    let y = if button.isFlipped() {
        INSET
    } else {
        bounds.size.height - DIAMETER - INSET
    };
    let x = bounds.size.width - DIAMETER - INSET;
    dot_layer.setFrame(CGRect::new(
        CGPoint::new(x, y),
        CGSize::new(DIAMETER, DIAMETER),
    ));
    let color = match dot {
        Dot::Critical => NSColor::systemRedColor(),
        Dot::Warning => NSColor::systemOrangeColor(),
        Dot::Info => NSColor::systemBlueColor(),
    };
    dot_layer.setBackgroundColor(Some(&color.CGColor()));
    dot_layer.setHidden(false);
}

/// The dot's layer among `layer`'s sublayers, added on the first draw.
fn dot_layer(layer: &CALayer) -> Retained<CALayer> {
    let name = NSString::from_str(LAYER_NAME);
    // SAFETY: the array is read here, on the main thread, before anything else
    // can change the button's layers.
    let sublayers = unsafe { layer.sublayers() };
    let found = sublayers.and_then(|layers| {
        layers
            .iter()
            .find(|sub| sub.name().is_some_and(|n| n.isEqualToString(&name)))
    });
    found.unwrap_or_else(|| {
        let dot_layer = CALayer::new();
        dot_layer.setName(Some(&name));
        dot_layer.setCornerRadius(DIAMETER / 2.0);
        layer.addSublayer(&dot_layer);
        dot_layer
    })
}
