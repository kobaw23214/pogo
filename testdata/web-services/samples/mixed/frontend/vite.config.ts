import { defineConfig } from 'vite';

// The page goes into the back end's static directory. Its addresses are
// relative: the platform serves it under a path of its own.
export default defineConfig({
  base: './',
  build: { outDir: '../src/main/resources/static', emptyOutDir: true },
});
