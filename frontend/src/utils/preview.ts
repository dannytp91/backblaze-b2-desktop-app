export type PreviewKind = "image" | "pdf" | "video" | "audio" | "text" | null;

const IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "gif", "webp", "bmp", "avif", "ico", "svg"]);
const VIDEO_EXTS = new Set(["mp4", "webm", "mov", "m4v"]);
const AUDIO_EXTS = new Set(["mp3", "wav", "ogg", "m4a", "flac"]);
const TEXT_EXTS = new Set([
  "txt", "md", "json", "yaml", "yml", "xml", "csv", "log",
  "ts", "tsx", "js", "jsx", "go", "py", "sh", "css", "html", "sql", "toml", "ini",
]);

function fileExt(name: string): string {
  const dot = name.lastIndexOf(".");
  if (dot < 0 || dot === name.length - 1) return "";
  return name.slice(dot + 1).toLowerCase();
}

export function previewKind(name: string, contentType?: string): PreviewKind {
  const ct = (contentType ?? "").toLowerCase().split(";")[0].trim();
  const ext = fileExt(name);

  if (ct.startsWith("image/") || IMAGE_EXTS.has(ext)) return "image";
  if (ct === "application/pdf" || ext === "pdf") return "pdf";
  if (ct.startsWith("video/") || VIDEO_EXTS.has(ext)) return "video";
  if (ct.startsWith("audio/") || AUDIO_EXTS.has(ext)) return "audio";
  if (ct.startsWith("text/") || ct === "application/json" || ct === "application/xml" || TEXT_EXTS.has(ext)) {
    return "text";
  }
  return null;
}

export function previewUrl(bucket: string, key: string, fileId?: string, contentType?: string): string {
  const params = new URLSearchParams({ bucket, key });
  if (fileId) params.set("fileId", fileId);
  if (contentType) params.set("contentType", contentType);
  return `/_preview?${params.toString()}`;
}
