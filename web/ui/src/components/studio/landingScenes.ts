import { cinemaPlanes, easeScene, sceneProgress, spreadScale } from "./landingMotionConfig";

type Paint = (progress: number) => void;

export function createLandingScenes(root: HTMLElement) {
  const find = (selector: string) => root.querySelector<HTMLElement>(selector)!;
  const stage = find(".opening-stage");
  if (!stage) return;
  const art = find(".opening-art");
  const edition = find(".opening-meta");
  const copy = find(".opening-copy");
  const title = find(".atlas-center");
  const orbit = find(".atlas-orbit");
  const watermark = find(".opening-watermark");
  const wires = find(".opening-wires");
  const papers = cinemaPlanes.map((plane) => ({ plane, node: find(".atlas-" + plane.id) }));
  const tracks: Paint[] = [];
  const arrival: Animation[] = [];
  let entered = false;

  function track(start: number, distance: number, paint: Paint) {
    let previous = -1;
    tracks.push((top) => {
      const progress = sceneProgress(top, start, distance);
      if (progress === previous) return;
      previous = progress;
      paint(progress);
    });
  }

  // All geometry is sampled at layout time. Transforms never feed back into
  // these measurements, even if the viewport changes halfway through a scene.
  function measure(viewport: number, max: number) {
    tracks.length = 0;
    const width = stage.offsetWidth,
      height = stage.offsetHeight;
    if (!width || !height) return;
    const tall = width <= height;
    const scale = spreadScale(width, height);
    // In portrait the board is centred with CSS translate, which offsetLeft omits.
    const left = art.getBoundingClientRect().left - stage.getBoundingClientRect().left;
    const spread = papers.map(({ plane, node }) => {
      const [x, y, angle] = tall ? plane.tall : plane.wide;
      const dx = (width * x) / 100 - (left + node.offsetLeft + node.offsetWidth / 2);
      const dy = (height * y) / 100 - (art.offsetTop + node.offsetTop + node.offsetHeight / 2);

      return (progress: number) => {
        const t = easeScene((progress - (11 - plane.z) * 0.012) / 0.86);
        const turn = plane.r + (angle - plane.r) * t;
        node.style.transform = `translate(${dx * t}px,${dy * t}px) rotate(${turn}deg) scale(${1 + (scale - 1) * t})`;
      };
    });
    const run = stage.parentElement!.offsetHeight - height;
    track(Math.max(height - viewport, 0), Math.max(1, run), (progress) => {
      for (const place of spread) place(progress);
      const hide = easeScene(progress / 0.31);
      const reveal = easeScene((progress - 0.56) / 0.34);
      copy.style.opacity = String(1 - hide);
      copy.style.visibility = hide === 1 ? "hidden" : "";
      copy.style.transform = "translateY(" + hide * 36 + "px)";
      title.style.opacity = String(reveal);
      title.style.transform = "scale(" + (0.78 + reveal * 0.22) + ")";
      orbit.style.rotate = progress * 125 + "deg";
      watermark.style.opacity = edition.style.opacity = String(1 - hide);
      wires.style.opacity = String(0.6 * (1 - hide));
    });

    // Stagger the layers, the workbench, the prints, then the final Pogo
    // cover. Use individual transform properties to preserve hover and focus.
    function enter(selector: string, x: number, y: number, rotation: number, zoom: number, delay = 0) {
      const node = find(selector);
      let top = 0;
      for (let el: HTMLElement | null = node; el && el !== root; el = el.offsetParent as HTMLElement | null)
        top += el.offsetTop;
      const start = Math.max(0, Math.min(top - root.clientHeight + viewport * delay, max - viewport * 0.35));
      const end = Math.min(max, start + viewport * 0.5);
      track(start, end - start, (progress) => {
        const remaining = 1 - easeScene(progress);
        node.style.translate = remaining ? x * remaining + "px " + y * remaining + "px" : "";
        node.style.rotate = remaining ? rotation * remaining + "deg" : "";
        node.style.scale = remaining ? String(1 + zoom * remaining) : "";
      });
    }
    enter(".anatomy-back", 80, 75, 18, -0.12);
    enter(".anatomy-mid", -62, 100, -22, -0.1);
    enter(".anatomy-dsh", 75, 42, 12, -0.16);
    enter(".anatomy-corner", -110, 94, -32, -0.2, 0.1);
    enter(".anatomy-front", 0, 55, 7, -0.08);
    enter(".demo-window", 0, 86, -3, -0.14);
    enter(".example-shortcut", -36, 60, -6, -0.05);
    enter(".example-memory", 0, 98, 4, -0.08, 0.04);
    enter(".example-group", 40, 76, 8, -0.04, 0.09);
    for (let i = 1; i <= 5; i++) {
      enter(".bp" + i, (3 - i) * 60, 72, (3 - i) * 12, -0.12, i * 0.04);
    }
  }

  function paint(top: number) {
    for (const update of tracks) update(top);
  }

  function arrive() {
    if (entered || !tracks.length) return;
    entered = true;
    if (root.scrollTop > 1 || typeof art.animate !== "function") return;
    // Opening the page (including dismissal of the sign-in dialog) deals
    // the papers from one stack. Scroll motion then opens the full atlas.
    for (const { plane, node } of papers) {
      const x = art.offsetWidth * 0.5 - node.offsetLeft - node.offsetWidth / 2;
      const y = art.offsetHeight * 0.49 - node.offsetTop - node.offsetHeight / 2;
      arrival.push(
        node.animate(
          [
            { translate: x + "px " + y + "px", rotate: -plane.r + "deg", scale: 0.76 },
            { translate: "0 0", rotate: "0deg", scale: 1 },
          ],
          { duration: 750, delay: 22 * plane.z, fill: "backwards", easing: "cubic-bezier(.18,.8,.22,1)" },
        ),
      );
    }
  }

  function reset() {
    for (const animation of arrival) animation.cancel();
    arrival.length = 0;
    tracks[0]?.(0);
    for (const update of tracks.slice(1)) update(Number.MAX_SAFE_INTEGER);
    tracks.length = 0;
  }
  // With motion off both layouts remain available, without a pinned scene.
  function openStill() {
    tracks[0]?.(Number.MAX_SAFE_INTEGER);
  }
  return { measure, paint, arrive, reset, openStill };
}
