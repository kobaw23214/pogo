import DOMPurify from "dompurify";

// This comes before every byte of the document, including any inline CSS.
// Keep the frame offline even when a stylesheet contains URLs or @imports.
const preamble = `<!doctype html><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:; base-uri 'none'; form-action 'none'"><meta name="referrer" content="no-referrer">`;

/** Build the static copy for an empty-sandbox iframe only. Never mount the
 *  supplied document in the application's DOM or create a workspace file. */
export function staticHTMLPreview(source: string): string {
  if (!DOMPurify.isSupported) return "";
  try {
    // Template content is inert even during parsing, before URLs are stripped.
    const template = document.createElement("template");
    template.innerHTML = source;
    const clean = DOMPurify.sanitize(template.content, {
      RETURN_DOM_FRAGMENT: true,
      USE_PROFILES: { html: true, svg: true, svgFilters: true },
      FORBID_TAGS: ["script", "base", "link", "meta", "iframe", "object", "embed", "form", "input", "button",
        "select", "textarea", "template", "noscript", "foreignObject", "use", "animate", "set"],
      FORBID_ATTR: ["href", "xlink:href", "srcset", "srcdoc", "action", "formaction", "target", "ping", "poster", "background"],
    });
    for (const item of clean.querySelectorAll("[src]")) {
      if (item.localName !== "img" || !/^data:image\/(?:png|jpeg|gif|webp|avif);base64,/i.test(item.getAttribute("src") ?? "")) {
        item.removeAttribute("src");
      }
    }
    template.content.replaceChildren(clean);
    return preamble + template.innerHTML;
  } catch {
    return "";
  }
}
