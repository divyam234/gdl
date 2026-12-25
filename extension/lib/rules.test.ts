import { describe, expect, test } from "bun:test";
import { evaluateCapture, matchCategoryForFile } from "./rules";
import { DEFAULT_SETTINGS } from "./storage";

describe("evaluateCapture", () => {
  const baseRules = DEFAULT_SETTINGS.interception;

  test("captures large archive downloads", () => {
    const res = evaluateCapture(
      { url: "https://cdn.example.com/ubuntu.iso", filename: "ubuntu.iso", fileSize: 500 * 1024 * 1024 },
      baseRules,
    );
    expect(res.shouldCapture).toBe(true);
  });

  test("skips files smaller than minFileSizeMB", () => {
    const res = evaluateCapture(
      { url: "https://cdn.example.com/small.zip", filename: "small.zip", fileSize: 512 * 1024 },
      baseRules,
    );
    expect(res.shouldCapture).toBe(false);
    expect(res.reason).toBe("below-min-size");
  });

  test("always captures .torrent files regardless of small size", () => {
    const res = evaluateCapture(
      { url: "https://tracker.example.com/linux.torrent", filename: "linux.torrent", fileSize: 32 * 1024 },
      baseRules,
    );
    expect(res.shouldCapture).toBe(true);
    expect(res.reason).toBe("torrent");
  });

  test("skips excluded domains and subdomains", () => {
    const res = evaluateCapture(
      { url: "https://files.localhost/archive.zip", fileSize: 100 * 1024 * 1024 },
      baseRules,
    );
    expect(res.shouldCapture).toBe(false);
    expect(res.reason).toBe("excluded-domain");
  });

  test("skips excluded extensions like pdf", () => {
    const res = evaluateCapture(
      { url: "https://example.com/report.pdf", filename: "report.pdf", fileSize: 20 * 1024 * 1024 },
      baseRules,
    );
    expect(res.shouldCapture).toBe(false);
    expect(res.reason).toBe("excluded-extension");
  });

  test("skips non-http schemes like blob:", () => {
    const res = evaluateCapture(
      { url: "blob:https://example.com/1234", filename: "export.zip", fileSize: 50 * 1024 * 1024 },
      baseRules,
    );
    expect(res.shouldCapture).toBe(false);
    expect(res.reason).toBe("unsupported-scheme");
  });
});

describe("matchCategoryForFile", () => {
  const cats = [
    { name: "ISOs", extensions: [".iso", "img"] },
    { name: "Video", extensions: ["mkv", "mp4"] },
  ];

  test("matches extension with or without leading dot", () => {
    expect(matchCategoryForFile("archlinux.iso", cats)).toBe("ISOs");
    expect(matchCategoryForFile("https://cdn.example.com/movie.mkv?token=1", cats)).toBe("Video");
    expect(matchCategoryForFile("readme.txt", cats)).toBeUndefined();
  });
});
