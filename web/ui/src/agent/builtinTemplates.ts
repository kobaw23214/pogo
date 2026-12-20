import { gt } from "@/i18n";
import templateCopy from "@/i18n/messages/agentTemplates";

// The server seeds five templates into a fresh workspace with Chinese names
// (web/studio.go). Once seeded they are plain data — renamed, rewritten or
// deleted like any other — so their text cannot simply move into the bundle.
// A template that still carries exactly the seeded name and description is
// shown in the reader's language; one somebody changed is shown as written.

type Seeded = keyof (typeof templateCopy)["messages"]["zh-CN"];
const seeded = templateCopy.messages["zh-CN"];
const byName = new Map<string, Seeded>((Object.keys(seeded) as Seeded[]).map((key) => [seeded[key].name, key]));

export interface TemplateText { name: string; description: string }

/** What to show for a template: the seeded text in the reader's language, or the template's own. */
export function templateText(template: { name: string; description?: string }): TemplateText {
  const key = byName.get(template.name);
  if (!key || (template.description ?? "") !== seeded[key].description) return { name: template.name, description: template.description ?? "" };
  return { name: gt(`agentTemplates.${key}.name`), description: gt(`agentTemplates.${key}.description`) };
}
