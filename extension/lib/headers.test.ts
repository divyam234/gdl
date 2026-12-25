import { describe, expect, test } from "bun:test";
import { buildAria2HeaderList, getTopLevelSite, mergeCookieHeader } from "./headers";

describe("mergeCookieHeader", () => {
  test("merges wire Cookie header with standard and partitioned cookies without duplicates", () => {
    const merged = mergeCookieHeader("session=wire123; theme=dark", [
      [
        { name: "session", value: "stale" },
        { name: "cf_clearance", value: "abc" },
      ],
      [{ name: "__Host-part", value: "chips99" }],
    ]);
    expect(merged).toBe("session=wire123; theme=dark; cf_clearance=abc; __Host-part=chips99");
  });

  test("returns undefined when no cookies are present", () => {
    expect(mergeCookieHeader(undefined, [[]])).toBeUndefined();
  });
});

describe("buildAria2HeaderList", () => {
  test("includes Cookie, Authorization, and Origin without duplicating existing headers", () => {
    const headers = buildAria2HeaderList({
      cookie: "sid=1",
      authorization: "Bearer tok_xyz",
      origin: "https://app.example.com",
      existing: ["X-Custom: 1"],
    });
    expect(headers).toEqual([
      "X-Custom: 1",
      "Cookie: sid=1",
      "Authorization: Bearer tok_xyz",
      "Origin: https://app.example.com",
    ]);
  });

  test("preserves existing Authorization header if caller supplied one", () => {
    const headers = buildAria2HeaderList({
      authorization: "Bearer fallback",
      existing: ["Authorization: Basic abc"],
    });
    expect(headers).toEqual(["Authorization: Basic abc"]);
  });
});

describe("getTopLevelSite", () => {
  test("extracts scheme and hostname", () => {
    expect(getTopLevelSite("https://sub.example.com:8443/path?a=1")).toBe("https://sub.example.com");
    expect(getTopLevelSite("blob:https://example.com/123")).toBeUndefined();
  });
});
