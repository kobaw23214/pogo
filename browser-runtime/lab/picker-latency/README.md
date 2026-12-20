# Element-picker latency on complex pages

Measures how long the element picker takes to draw its outline after the
pointer enters an element, on local pages built to be hard: tens of thousands
of nodes, endless CSS animations, timer-driven text, `requestAnimationFrame`
style writes, a carousel, canvas and video, same- and cross-origin iframes
(one of them an ever-changing "advertisement"), shadow DOM, a fixed banner, an
appending feed, and all of them together (`portal`). Everything is served from
loopback by `fixtures.mjs`; nothing is fetched from the internet.

`measure.mjs` drives the worker's real HTTP routes (`createWorker` with a
headless Chromium) and the UI's real picker state machine, bundled from
`pogo/web/ui/src/agent/browserPicker.ts`, behind a small model of the
`NativeBrowserPane.vue` code that runs selection (frame refresh, live state
pushes, screenshot adoption). Production adds the Go server hop, the Wayland
compositor and the network to the viewer.

```bash
node lab/picker-latency/bundle-ui.mjs ../web/ui /tmp/picker-ui.mjs
node lab/picker-latency/measure.mjs --ui /tmp/picker-ui.mjs --pane after --rounds 2 --out /tmp/after.json
```

For a baseline, export an older commit (`git archive <commit> pogo/browser-runtime/src pogo/web/ui`),
link `node_modules` into it, bundle its UI and pass `--runtime <its browser-runtime>`
and `--pane before` (the pane logic before point-certified screenshots).
`--scenarios a,b` limits the pages, `--trace 1` records every preview request
per target.

Per scenario the summary reports how many targets got their outline within
3 s (`shown`/`targets`), the latency from entering the target to the outline
(`p50_ms`, `p95_ms`), boxes drawn that did not contain the pointer (`wrong`),
the first frame's state, view-only frames and certified screenshots adopted,
and request counts.

## In the Docker image, on real pages

Headless Chromium on a Mac renders a frame in a few milliseconds; the
`pogo-browser` image renders with Wayland/pixman in software, where one
screenshot of a busy page takes 60–140 ms. Measure there too. Start a worker
from the image with the production security options, its own token and the
default (internet) network, and only `claude-` names:

```bash
docker run -d --name claude-pick-worker --init --security-opt no-new-privileges:true \
  --security-opt seccomp=seccomp.json --cap-drop ALL --read-only \
  --tmpfs /tmp:size=1g,exec,mode=1777 --shm-size 1g --memory 3g --cpus 2 --pids-limit 1024 \
  -e POGO_BROWSER_TOKEN="$TOKEN" -p 127.0.0.1:17788:7788 <pogo-browser image>
```

To measure changed runtime sources, build a `claude-` image `FROM` that image
with `COPY src/ /app/src/`.

`measure-remote.mjs` then drives it on real pages with the bundled UI state
machine (targets are visible elements spread over the first screen, read in
the worker's page; points with no selectable element count as `empty`):

```bash
POGO_BROWSER_TOKEN="$TOKEN" node lab/picker-latency/measure-remote.mjs --base http://127.0.0.1:17788 \
  --ui /tmp/picker-ui.mjs --sites https://www.qianwenai.com/,https://www.sina.com.cn/ --rounds 2 --out /tmp/remote.json
```

`frame-sync.mjs` checks the assumption point certification rests on: a
screenshot always shows a frame rendered between the two reads around it,
so observing the point in each of those frames (in their ResizeObserver
phase) proves what the screenshot shows there. It prints how many captures
showed an observed frame (`captured_elsewhere` must be 0); `--late` adds page
writes after the observation, which must be reported as late frames.

```bash
POGO_BROWSER_TOKEN="$TOKEN" node lab/picker-latency/frame-sync.mjs --base http://127.0.0.1:17788 --rounds 60
```
