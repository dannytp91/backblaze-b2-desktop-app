import type { ObjectItem } from "../../bindings/b2desktop/internal/b2client/models";

export type FormatCategory = "All" | "PDF" | "Images" | "Videos" | "Documents";

export const FORMAT_CATEGORIES: readonly FormatCategory[] = [
  "All",
  "PDF",
  "Images",
  "Videos",
  "Documents",
];

const EXT_MAP: Record<Exclude<FormatCategory, "All">, readonly string[]> = {
  PDF: [".pdf"],
  Images: [".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".svg"],
  Videos: [".mp4", ".mov", ".mkv", ".webm", ".avi"],
  Documents: [".doc", ".docx", ".txt", ".md", ".rtf", ".csv", ".xls", ".xlsx", ".ppt", ".pptx"],
};

function getExtension(name: string): string {
  const slash = name.lastIndexOf("/");
  const base = slash >= 0 ? name.slice(slash + 1) : name;
  const dot = base.lastIndexOf(".");
  if (dot <= 0) return "";
  return base.slice(dot).toLowerCase();
}

export function matchesFormat(item: ObjectItem, category: FormatCategory): boolean {
  if (category === "All" || item.isFolder) {
    return true;
  }

  const ext = getExtension(item.name);
  if (ext && EXT_MAP[category].includes(ext)) {
    return true;
  }

  const mime = (item.contentType || "").toLowerCase().split(";")[0].trim();
  if (!mime) return false;

  switch (category) {
    case "PDF":
      return mime === "application/pdf";
    case "Images":
      return mime.startsWith("image/");
    case "Videos":
      return mime.startsWith("video/");
    case "Documents":
      return (
        mime.startsWith("text/") ||
        mime.startsWith("application/vnd.openxmlformats-") ||
        mime === "application/msword"
      );
  }
}

export function filterObjectsByFormat(
  items: readonly ObjectItem[],
  category: FormatCategory,
): ObjectItem[] {
  if (category === "All") {
    return [...items];
  }
  return items.filter((item) => matchesFormat(item, category));
}
