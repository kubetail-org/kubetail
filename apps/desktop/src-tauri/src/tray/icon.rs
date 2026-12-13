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

//! The tray icon's dot drawn into a colour icon, as Windows and Linux show it.
//! macOS draws its own (`macos.rs`).

use tauri::image::Image;

use super::Dot;

/// The dot's diameter, and the clear ring cut around it so it reads against
/// the logo, as fractions of the icon's shorter side.
const DOT_DIAMETER: f32 = 0.42;
const DOT_GAP: f32 = 0.08;

/// The dot's colour.
fn rgb(dot: Dot) -> [u8; 3] {
    match dot {
        Dot::Info => [0x3b, 0x82, 0xf6],
        Dot::Warning => [0xf5, 0x9e, 0x0b],
        Dot::Critical => [0xdc, 0x26, 0x26],
    }
}

/// `icon` with `dot` in its top-right corner, the logo cleared in a ring around
/// it. Edges are antialiased over one pixel.
pub fn with_dot(icon: &Image<'_>, dot: Dot) -> Image<'static> {
    let (width, height) = (icon.width(), icon.height());
    let side = width.min(height) as f32;
    let radius = side * DOT_DIAMETER / 2.0;
    let gap = side * DOT_GAP;
    let (cx, cy) = (width as f32 - radius, radius);
    let color = rgb(dot).map(f32::from);

    let mut rgba = icon.rgba().to_vec();
    for (i, px) in rgba.as_chunks_mut::<4>().0.iter_mut().enumerate() {
        let x = (i as u32 % width) as f32 + 0.5;
        let y = (i as u32 / width) as f32 + 0.5;
        let distance = ((x - cx).powi(2) + (y - cy).powi(2)).sqrt();
        let cut = (radius + gap - distance + 0.5).clamp(0.0, 1.0);
        if cut == 0.0 {
            continue;
        }
        let fill = (radius - distance + 0.5).clamp(0.0, 1.0);
        // What remains of the logo, then the dot over it.
        let under = f32::from(px[3]) / 255.0 * (1.0 - cut);
        let alpha = fill + under * (1.0 - fill);
        if alpha == 0.0 {
            *px = [0; 4];
            continue;
        }
        for (logo, dot) in px[..3].iter_mut().zip(color) {
            let mixed = (dot * fill + f32::from(*logo) * under * (1.0 - fill)) / alpha;
            *logo = mixed.round() as u8;
        }
        px[3] = (alpha * 255.0).round() as u8;
    }
    Image::new_owned(rgba, width, height)
}

#[cfg(test)]
mod tests {
    use super::*;

    /// The pixel at `(x, y)` of `image`.
    fn pixel(image: &Image<'_>, x: u32, y: u32) -> [u8; 4] {
        let i = ((y * image.width() + x) * 4) as usize;
        image.rgba()[i..i + 4].try_into().unwrap()
    }

    #[test]
    fn the_dot_sits_top_right_in_a_cleared_ring_and_leaves_the_rest() {
        let blue = [0, 0, 255, 255];
        let icon = Image::new_owned(blue.repeat(100 * 100), 100, 100);

        let dotted = with_dot(&icon, Dot::Critical);

        assert_eq!((dotted.width(), dotted.height()), (100, 100));
        // The dot's radius is 21px, centred at (79, 21); its ring reaches 29px.
        assert_eq!(pixel(&dotted, 79, 21), [0xdc, 0x26, 0x26, 255], "the dot");
        assert_eq!(pixel(&dotted, 79, 46), [0, 0, 0, 0], "the ring below it");
        assert_eq!(pixel(&dotted, 52, 21), [0, 0, 0, 0], "the ring beside it");
        assert_eq!(pixel(&dotted, 20, 80), blue, "the logo");
        assert_eq!(pixel(&dotted, 99, 99), blue, "the corner below the ring");
    }

    #[test]
    fn a_transparent_icon_gets_the_dot_alone() {
        let icon = Image::new_owned(vec![0; 10 * 10 * 4], 10, 10);

        let dotted = with_dot(&icon, Dot::Warning);

        assert_eq!(pixel(&dotted, 8, 2), [0xf5, 0x9e, 0x0b, 255]);
        assert_eq!(pixel(&dotted, 0, 9), [0, 0, 0, 0]);
    }

    #[test]
    fn an_info_dot_is_blue() {
        let icon = Image::new_owned(vec![0; 10 * 10 * 4], 10, 10);

        let dotted = with_dot(&icon, Dot::Info);

        assert_eq!(pixel(&dotted, 8, 2), [0x3b, 0x82, 0xf6, 255]);
    }
}
