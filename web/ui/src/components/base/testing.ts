import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";

/**
 * Test support for the base components. There is no DOM in this project's
 * test run, so a component is rendered to a string and its markup — roles,
 * names, states, the tab order — is asserted on; what it does with a key or a
 * clock is tested through the plain modules beside it (roving, tip, menu,
 * toastStore).
 */

/**
 * tidy makes server-rendered markup stable to assert on: no scoped-style
 * attributes (on the component's own elements or on slotted ones), no fragment
 * or teleport comments, and each class list in alphabetical order (Vue emits
 * bound classes before static ones).
 */
export function tidy(html: string): string {
  return html
    .replace(/ data-v-[0-9a-f]+(-s)?(="")?/g, "")
    .replace(/<!--[\s\S]*?-->/g, "")
    .replace(/class="([^"]*)"/g, (_, list: string) => `class="${list.split(/\s+/).filter(Boolean).sort().join(" ")}"`);
}

type Slots = Record<string, (scope: never) => unknown>;

/** Render one component with props and slots; returns its markup and whatever it teleported to <body>. */
export async function renderBase(component: Component, props: Record<string, unknown> = {}, slots: Slots = {}) {
  const context: { teleports?: Record<string, string> } = {};
  const html = await renderToString(createSSRApp({ render: () => h(component, props, slots as never) }), context);
  return { html: tidy(html), body: tidy(context.teleports?.body ?? "") };
}

/** The opening tags of every element with this tag name, in order. */
export function openingTags(html: string, name: string): string[] {
  return html.match(new RegExp(`<${name}[^>]*>`, "g")) ?? [];
}
