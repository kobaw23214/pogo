import { defineComponent, h, markRaw, type Component } from "vue";
import { LINE_ICON_ATTRS, LINE_SHAPE_ATTRS } from "./stroke";

/**
 * How an icon of the family is written down: its shapes on a 24 grid, made
 * into a component that draws them with the family's line (./stroke.ts).
 * lineIcons.ts writes the family with these; agentIcons.ts writes an Agent's
 * own marks with them, so the two are one way of drawing.
 */
export type Shape = readonly [tag: "path" | "circle" | "rect", attrs: Record<string, string | number>];
export const p = (d: string): Shape => ["path", { d }];
export const c = (cx: number, cy: number, r: number): Shape => ["circle", { cx, cy, r }];
export const r = (x: number, y: number, width: number, height: number, rx: number): Shape => ["rect", { x, y, width, height, rx }];
export const dot = (cx: number, cy: number): Shape => ["circle", { cx, cy, r: 1.15, fill: "currentColor", stroke: "none" }];
export const solid = (d: string): Shape => ["path", { d, fill: "currentColor", stroke: "none" }];

/**
 * `grid` is the grid the shapes were drawn on, when that is not 24: an icon
 * taken in from a component that drew it on 20 or 16 keeps its own numbers and
 * is scaled as a whole. The line does not scale (./stroke.ts), so it comes out
 * as wide as every other icon's.
 */
export function icon(name: string, shapes: Shape[], grid = 24): Component {
  return markRaw(defineComponent({
    name: `LineIcon${name}`,
    setup() {
      // A shape that states its own stroke ("none": a filled mark) keeps it; the rest take the family's line.
      return () => {
        const drawn = shapes.map(([tag, attrs]) => h(tag, attrs.stroke === "none" ? attrs : { ...LINE_SHAPE_ATTRS, ...attrs }));
        return h("svg", { ...LINE_ICON_ATTRS, "aria-hidden": "true", focusable: "false" }, grid === 24 ? drawn : [h("g", { transform: `scale(${24 / grid})` }, drawn)]);
      };
    },
  }));
}
