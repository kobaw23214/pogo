import { defineConfig, mergeConfig } from "vite";
import base from "../vite.config.ts";

// Builds the one gallery page, for looking at it without a dev server:
//
//   npx vite build --config dev/base-components.vite.config.ts \
//     --base /gallery/ --outDir <folder>/gallery --emptyOutDir
//
// then serve <folder> (vite preview does) and open /gallery/dev/base-components.html.
// With the dev server it needs no build: /dev/base-components.html.
export default mergeConfig(base, defineConfig({ build: { rollupOptions: { input: "dev/base-components.html" } } }));
