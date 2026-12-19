# Provider icons

The model providers' marks, drawn by `ProviderIcon` (`src/components/primitives/provider-icon.tsx`).
They come from [Lobe Icons](https://github.com/lobehub/lobe-icons) 1.107.0
(`@lobehub/icons-static-svg`), under the MIT license in [`LICENSE`](LICENSE). Each mark is its
company's trademark, used to name the provider.

Each file is the upstream SVG with its `style`, `width`, `height` and `<title>` removed: the CSP
refuses a `style` attribute, and the icon takes its size from its class and its colour from the text.
A new provider's mark is added the same way and mapped by the provider's id in `ProviderIcon`.
