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

//! Holds the macOS traffic lights where a window's bar wants them. tao insets them,
//! but AppKit lays the title bar out again on a resize, a new title or a new
//! appearance and puts the buttons back, and tao re-applies the inset only from a
//! redraw of its view, which the webview covers. So each window watches its close
//! button and the title bar holding it, and once AppKit moves either, insets them
//! again on the next turn of the main queue, after the layout is done. The inset's
//! own moves post the same notifications, and are ignored, or each pass would queue
//! the next.

use std::cell::{Cell, RefCell};
use std::ptr::NonNull;
use std::rc::Rc;

use block2::RcBlock;
use objc2::rc::Retained;
use objc2::runtime::{NSObjectProtocol, ProtocolObject};
use objc2_app_kit::{
    NSButton, NSView, NSViewFrameDidChangeNotification, NSWindow, NSWindowButton,
    NSWindowWillCloseNotification,
};
use objc2_foundation::{NSNotification, NSNotificationCenter, NSOperationQueue};

type Observers = Rc<RefCell<Vec<Retained<ProtocolObject<dyn NSObjectProtocol>>>>>;

// coverage:ignore-start AppKit lays out only a real window, on the main thread
/// Insets `window`'s traffic lights to `(x, y)`, as tao's `traffic_light_position`
/// means them, now and whenever AppKit moves them, until the window closes. Must
/// run on the main thread.
pub fn hold_inset(window: &NSWindow, x: f64, y: f64) {
    inset(window, x, y);
    let Some(([close, _, _], title_bar)) = buttons_and_title_bar(window) else {
        return;
    };

    let center = NSNotificationCenter::defaultCenter();
    let observers = Observers::default();
    let insetting = Rc::new(Cell::new(false));
    let on_move = RcBlock::new(move |notification: NonNull<NSNotification>| {
        if insetting.get() {
            return;
        }
        let Some(window) = window_of(notification) else {
            return;
        };
        let insetting = Rc::clone(&insetting);
        let later = RcBlock::new(move || {
            insetting.set(true);
            inset(&window, x, y);
            insetting.set(false);
        });
        unsafe { NSOperationQueue::mainQueue().addOperationWithBlock(&later) };
    });
    // The list holds this observer too, so the close empties it.
    let on_close = RcBlock::new({
        let observers = Rc::clone(&observers);
        move |_: NonNull<NSNotification>| {
            let center = NSNotificationCenter::defaultCenter();
            for observer in observers.borrow_mut().drain(..) {
                unsafe { center.removeObserver(observer.as_ref()) };
            }
        }
    });

    let mut observing = observers.borrow_mut();
    for view in [&*close, &*title_bar] {
        view.setPostsFrameChangedNotifications(true);
        observing.push(unsafe {
            center.addObserverForName_object_queue_usingBlock(
                Some(NSViewFrameDidChangeNotification),
                Some(view),
                None,
                &on_move,
            )
        });
    }
    observing.push(unsafe {
        center.addObserverForName_object_queue_usingBlock(
            Some(NSWindowWillCloseNotification),
            Some(window),
            None,
            &on_close,
        )
    });
}

/// The window of the view a frame notification is about.
fn window_of(notification: NonNull<NSNotification>) -> Option<Retained<NSWindow>> {
    let notification = unsafe { notification.as_ref() };
    notification.object()?.downcast::<NSView>().ok()?.window()
}

/// The close, miniaturize and zoom buttons, and the title bar view that holds them.
fn buttons_and_title_bar(window: &NSWindow) -> Option<([Retained<NSView>; 3], Retained<NSView>)> {
    let [close, miniaturize, zoom] = [
        NSWindowButton::CloseButton,
        NSWindowButton::MiniaturizeButton,
        NSWindowButton::ZoomButton,
    ]
    .map(|kind| window.standardWindowButton(kind));
    let (close, miniaturize, zoom) = (close?, miniaturize?, zoom?);
    let title_bar = unsafe { close.superview()?.superview()? };
    let view = |button: Retained<NSButton>| Retained::into_super(Retained::into_super(button));
    Some(([view(close), view(miniaturize), view(zoom)], title_bar))
}

/// What tao's `inset_traffic_lights` does: grows the title bar to `button + y`,
/// anchored to the window's top, then spaces the buttons from `x`. The spacing is
/// read after the title bar moves, which can lay the buttons out again, and from
/// the minimize-to-zoom gap, which a close button put back alone leaves as it was.
/// Leaves them be when they are there already, to within AppKit's rounding to the
/// backing pixel.
fn inset(window: &NSWindow, x: f64, y: f64) {
    let Some((buttons, title_bar)) = buttons_and_title_bar(window) else {
        return;
    };

    let mut frame = title_bar.frame();
    frame.size.height = buttons[0].frame().size.height + y;
    frame.origin.y = window.frame().size.height - frame.size.height;
    let current = title_bar.frame();
    if !near(frame.origin.y, current.origin.y) || !near(frame.size.height, current.size.height) {
        title_bar.setFrame(frame);
    }

    let [_, miniaturize, zoom] = buttons.each_ref().map(|button| button.frame().origin.x);
    let spacing = zoom - miniaturize;
    for (i, button) in buttons.iter().enumerate() {
        let target = x + i as f64 * spacing;
        let mut origin = button.frame().origin;
        if !near(origin.x, target) {
            origin.x = target;
            button.setFrameOrigin(origin);
        }
    }
}

/// Within half a point, under any backing scale's rounding.
fn near(a: f64, b: f64) -> bool {
    (a - b).abs() < 0.5
}
// coverage:ignore-stop
