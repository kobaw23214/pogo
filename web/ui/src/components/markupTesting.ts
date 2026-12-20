import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n } from "@/i18n";
import { tidy } from "@/components/base/testing";

/**
 * Test support for the sign-in, task, file and notification components:
 * renders one to a string with the app's language runtime installed (they
 * take their words from it), and tidies the markup the way the base
 * components' tests do. There is no DOM in this project's test run, so what
 * is asserted on is the markup — names, states, what points at what.
 */
export async function renderWithWords(component: Component, props: Record<string, unknown> = {}): Promise<string> {
  const app = createSSRApp({ render: () => h(component, props) }).use(i18n);
  return tidy(await renderToString(app));
}

/** The value of one attribute of an opening tag, or undefined when it is not there. */
export function attr(tag: string | undefined, name: string): string | undefined {
  return tag === undefined ? undefined : new RegExp(` ${name}="([^"]*)"`).exec(tag)?.[1];
}

/** Text content with the tags taken out and runs of space collapsed. */
export function textOf(html: string): string {
  return html.replace(/<[^>]*>/g, " ").replace(/\s+/g, " ").trim();
}
