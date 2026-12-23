// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

afterEach(() => vi.unstubAllGlobals());

it.each([{ link: {} }, { link: { url: "javascript:alert(1)", expires_at: "invalid" } }, {}])(
  "rejects a malformed public link response",
  async (data) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json(data)));
    await expect(new ApiClient("https://example.test").issuePublicLink("issue")).rejects.toThrow("Invalid public link");
  },
);
