import { describe, expect, it } from "vitest";
import { previewKind, previewUrl } from "./preview";

describe("preview utils", () => {
  it("classifies images, pdf, video, audio, text, and unsupported files", () => {
    expect(previewKind("photo.JPG", "b2/x-auto")).toBe("image");
    expect(previewKind("doc.pdf", "application/pdf")).toBe("pdf");
    expect(previewKind("clip.mp4")).toBe("video");
    expect(previewKind("song.mp3")).toBe("audio");
    expect(previewKind("config.json", "application/json")).toBe("text");
    expect(previewKind("archive.zip", "application/zip")).toBeNull();
  });

  it("builds properly encoded /_preview streaming URLs", () => {
    const url = previewUrl("my-bucket", "photos/Autumn Park.jpg", "fid-1", "image/jpeg");
    expect(url).toBe(
      "/_preview?bucket=my-bucket&key=photos%2FAutumn+Park.jpg&fileId=fid-1&contentType=image%2Fjpeg",
    );
  });
});
