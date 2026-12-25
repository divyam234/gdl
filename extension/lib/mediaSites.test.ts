import { describe, expect, test } from "bun:test";
import { buildExtractorIndex, matchUrlAgainstExtractors } from "./mediaSites";

const SAMPLE_EXTRACTORS = [
  "generic",
  "html5",
  "youtube",
  "youtube:tab",
  "youtube:search",
  "vimeo",
  "vimeo:album",
  "twitch:stream",
  "twitch:vod",
  "twitter",
  "instagram",
  "reddit",
  "soundcloud",
  "bbc.co.uk",
  "archive.org",
  "GoogleDrive",
  "bilibili",
  "crunchyroll",
  "BrokenSite (CURRENTLY BROKEN)",
];

describe("buildExtractorIndex & matchUrlAgainstExtractors", () => {
  const index = buildExtractorIndex(SAMPLE_EXTRACTORS);

  test("matches sites dynamically from yt-dlp extractor list", () => {
    expect(matchUrlAgainstExtractors("https://www.youtube.com/watch?v=LXb3EKWsInQ", index)).toEqual({
      name: "Youtube",
      label: "Youtube media detected",
    });
    expect(matchUrlAgainstExtractors("https://vimeo.com/123456", index)?.name).toBe("Vimeo");
    expect(matchUrlAgainstExtractors("https://clips.twitch.tv/FunClip", index)?.name).toBe("Twitch");
    expect(matchUrlAgainstExtractors("https://www.bbc.co.uk/iplayer/episode/123", index)?.name).toBe(
      "bbc.co.uk",
    );
    expect(matchUrlAgainstExtractors("https://archive.org/details/sample", index)?.name).toBe(
      "archive.org",
    );
    expect(matchUrlAgainstExtractors("https://drive.google.com/file/d/abc/view", index)?.name).toBe(
      "GoogleDrive",
    );
  });

  test("resolves shortener domains only when target extractor is present", () => {
    expect(matchUrlAgainstExtractors("https://youtu.be/LXb3EKWsInQ", index)?.name).toBe("Youtube");
    expect(matchUrlAgainstExtractors("https://x.com/user/status/123", index)?.name).toBe("Twitter");
    expect(matchUrlAgainstExtractors("https://b23.tv/abc", index)?.name).toBe("Bilibili");

    const emptyIndex = buildExtractorIndex(["generic"]);
    expect(matchUrlAgainstExtractors("https://youtu.be/LXb3EKWsInQ", emptyIndex)).toBeNull();
  });

  test("ignores generic, broken extractors, non-media sites, and localhost", () => {
    expect(matchUrlAgainstExtractors("https://github.com/divyam234/gdl", index)).toBeNull();
    expect(matchUrlAgainstExtractors("https://www.google.com/search?q=gdl", index)).toBeNull();
    expect(matchUrlAgainstExtractors("https://brokensite.com/watch/1", index)).toBeNull();
    expect(matchUrlAgainstExtractors("http://localhost:6800/", index)).toBeNull();
    expect(matchUrlAgainstExtractors("http://127.0.0.1:6800/", index)).toBeNull();
    expect(matchUrlAgainstExtractors("chrome://extensions/", index)).toBeNull();
  });

  test("matches direct HLS/DASH manifests", () => {
    expect(matchUrlAgainstExtractors("https://cdn.example.com/live/master.m3u8", index)?.name).toBe(
      "Stream",
    );
  });
});
