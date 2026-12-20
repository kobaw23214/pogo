import { cssVar } from "@/theme";
import { currentDiagramPalette, paletteVariables } from "@/theme/diagramPalettes";

import { healStaleChunk } from "@/staleChunk";

let mermaidPromise: Promise<(typeof import("mermaid"))["default"]> | undefined;
let purifierPromise: Promise<(typeof import("dompurify"))["default"]> | undefined;
let initialized = false;
let renderSequence = 0;

/**
 * resetTheme makes the next render re-initialize with the current skin.
 *
 * Mermaid resolves colours once, at initialize, and writes them into the SVG it
 * produces — so a diagram already on screen cannot be re-styled, only re-rendered.
 * MermaidDiagram watches the skin and does exactly that; this is the half that
 * makes the re-render pick up new colours instead of repeating the old ones.
 */
export function resetMermaidTheme(): void {
  initialized = false;
}

async function loadMermaid() {
  mermaidPromise ??= import("mermaid").then((module) => module.default, healStaleChunk);
  const mermaid = await mermaidPromise;
  if (!initialized) {
    // htmlLabels is a global option; the per-diagram flowchart.htmlLabels form is
    // deprecated and does not switch label rendering. Turning it off keeps every
    // label an SVG <text> node, so no foreignObject/XHTML ever reaches the DOM —
    // that is what makes the sanitizing step below simple and the labels visible.
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: "strict",
      suppressErrorRendering: true,
      htmlLabels: false,
      theme: "base",
      // Read off the skin rather than fixed: a diagram is content on the
      // conversation surface, and a white-on-white flowchart in a dark skin is
      // the most visible way to get this wrong. darkMode tells mermaid which
      // direction to derive the shades it computes for itself. A chosen colour
      // palette then overrides the skin-read values it cares about; the default
      // palette returns null and everything stays exactly as the skin painted it.
      themeVariables: (() => {
        const darkMode = document.documentElement.classList.contains("dark");
        const canvas = cssVar("--el-bg-color", "#ffffff");
        const ink = cssVar("--el-text-color-primary", "#111827");
        return {
          darkMode,
          background: canvas,
          primaryColor: cssVar("--pg-diagram-node", "#f4f4f5"),
          primaryTextColor: ink,
          // The frame's own tones (ui-details 06): a node's edge is the border colour
          // of a control, and a connector the quiet ink that still clears 4.5:1.
          primaryBorderColor: cssVar("--el-border-color", "#d3ccc2"),
          secondaryColor: cssVar("--pg-diagram-alt", "#fefce8"),
          tertiaryColor: cssVar("--el-fill-color-lighter", "#f8fafc"),
          lineColor: cssVar("--el-text-color-placeholder", "#79736a"),
          textColor: ink,
          clusterBkg: cssVar("--pg-diagram-cluster", "#fffde7"),
          clusterBorder: cssVar("--el-border-color", "#c9bc64"),
          fontFamily: "-apple-system, BlinkMacSystemFont, Segoe UI, PingFang SC, Microsoft YaHei, sans-serif",
          ...paletteVariables(currentDiagramPalette.value, darkMode, canvas, ink),
        };
      })(),
      flowchart: { htmlLabels: false },
    });
    initialized = true;
  }
  return mermaid;
}

function containsExternalURL(value: string): boolean {
  for (const match of value.matchAll(/url\(\s*(['"]?)(.*?)\1\s*\)/gi)) {
    if (!match[2].trim().startsWith("#")) return true;
  }
  return false;
}

/**
 * Mermaid output is not guaranteed to be well-formed XML, so an SVG-namespace
 * parse is only the preferred path: an HTML parse is tolerant and still yields
 * a real <svg> element to inspect.
 */
function parseSVG(markup: string): SVGElement {
  const xml = new DOMParser().parseFromString(markup, "image/svg+xml");
  if (!xml.querySelector("parsererror") && xml.documentElement.localName.toLowerCase() === "svg") {
    return xml.documentElement as unknown as SVGElement;
  }
  const html = new DOMParser().parseFromString(markup, "text/html");
  const svg = html.querySelector("svg");
  if (!svg) throw new Error("Mermaid returned no SVG element");
  return svg;
}

async function sanitizeSVG(input: string): Promise<string> {
  purifierPromise ??= import("dompurify").then((module) => module.default, healStaleChunk);
  const purifier = await purifierPromise;
  // Labels are plain SVG text now, so foreignObject can stay forbidden: it is the
  // element that carries embeddable HTML (and the img/src escape used by known
  // Mermaid XSS reports).
  const clean = purifier.sanitize(input, {
    USE_PROFILES: { svg: true, svgFilters: true },
    FORBID_TAGS: ["script", "foreignObject", "a", "use", "image"],
  });

  const svg = parseSVG(clean);
  for (const element of [svg, ...Array.from(svg.querySelectorAll("*"))]) {
    for (const attribute of Array.from(element.attributes)) {
      const name = attribute.name.toLowerCase();
      const value = attribute.value.trim();
      if (name.startsWith("on") || name === "src") {
        element.removeAttribute(attribute.name);
      } else if ((name === "href" || name === "xlink:href") && !value.startsWith("#")) {
        element.removeAttribute(attribute.name);
      } else if (containsExternalURL(value)) {
        element.removeAttribute(attribute.name);
      }
    }
  }

  for (const style of Array.from(svg.querySelectorAll("style"))) {
    const css = style.textContent ?? "";
    if (/@import|expression\s*\(|javascript:|data:/i.test(css) || containsExternalURL(css)) {
      style.remove();
    }
  }
  return svg.outerHTML;
}

/**
 * Checks a source against mermaid's own parser without drawing it: null when
 * it parses, mermaid's message when it does not. It is how a block that may be
 * mended or written again is judged (blocks/blockRepair.ts). Mermaid failing
 * to load is not the source's fault, and rejects instead.
 */
export async function parseMermaid(source: string): Promise<string | null> {
  const mermaid = await loadMermaid();
  try {
    await mermaid.parse(source);
    return null;
  } catch (cause) {
    return cause instanceof Error ? cause.message : String(cause);
  }
}

export async function renderMermaid(source: string): Promise<string> {
  const mermaid = await loadMermaid();
  const id = `pi-mermaid-${++renderSequence}`;
  const result = await mermaid.render(id, source);
  return sanitizeSVG(result.svg);
}
