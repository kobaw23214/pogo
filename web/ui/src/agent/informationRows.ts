import type { InformationEntry } from "@/api/information";
import { formatSize } from "./fileRows";

type FileType = "word" | "excel" | "powerpoint" | "pdf" | "image" | "text" | "file";

/** A short, readable type when there is no text excerpt to show. */
export function informationFileType(entry: Pick<InformationEntry, "file" | "name">): FileType {
  const name = entry.file?.name || entry.name, mime = (entry.file?.mime || "").split(";", 1)[0]!.trim().toLowerCase();
  if (/\.(?:docx?|docm|dotx?|dotm)$/i.test(name)) return "word";
  if (/\.(?:xlsx?|xlsm|xlsb|xltx?|xltm)$/i.test(name)) return "excel";
  if (/\.(?:pptx?|pptm|ppsx?|ppsm|potx?|potm)$/i.test(name)) return "powerpoint";
  if (/\.pdf$/i.test(name)) return "pdf";
  if (/\.(?:png|jpe?g|gif|webp|svg|avif|bmp|tiff?|ico|heic)$/i.test(name)) return "image";
  if (/\.(?:md|markdown|txt|csv|tsv|json|ya?ml|log|xml|html?|css|[cm]?js|jsx|tsx?|go|py|sh)$/i.test(name)) return "text";
  if (/msword|wordprocessingml|vnd\.ms-word/.test(mime)) return "word";
  if (/vnd\.ms-excel|spreadsheetml/.test(mime)) return "excel";
  if (/vnd\.ms-powerpoint|presentationml/.test(mime)) return "powerpoint";
  if (mime === "application/pdf") return "pdf";
  if (mime.startsWith("image/")) return "image";
  if (mime.startsWith("text/") || /^application\/(?:[\w.+-]+\+)?(?:json|xml|yaml|javascript|typescript)$/.test(mime)) return "text";
  return "file";
}

export function informationRowSummary(entry: InformationEntry, t: (key: string) => string, locale: string): string {
  if (entry.kind === "folder") return "";
  if (entry.excerpt) return entry.excerpt;
  if (entry.kind === "shortcut") return t("information.shortcut");
  return [t(`information.fileType.${informationFileType(entry)}`), entry.file ? formatSize(entry.file.size, locale) : ""].filter(Boolean).join(" · ");
}
