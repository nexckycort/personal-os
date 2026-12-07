import { describe, expect, it } from "vitest";
import { formatBytes, formatCell, formatDuration, formatPercent, humanize, relativeTime } from "./format";

describe("format", () => {
  it("formats bytes in IEC units", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(1536)).toBe("1.5 KiB");
    expect(formatBytes(30.8 * 1024 ** 3)).toBe("30.8 GiB");
    expect(formatBytes(undefined)).toBe("—");
  });
  it("formats durations", () => {
    expect(formatDuration(42)).toBe("42s");
    expect(formatDuration(3 * 3600 + 120)).toBe("3h 2m");
    expect(formatDuration(2 * 86400 + 3600)).toBe("2d 1h 0m");
  });
  it("formats percents and labels", () => {
    expect(formatPercent(45.25, 1)).toBe("45.3%");
    expect(humanize("cpu_percent")).toBe("Cpu percent");
  });
  it("renders relative time", () => {
    const now = Date.parse("2026-01-01T00:10:00Z");
    expect(relativeTime("2026-01-01T00:00:00Z", now)).toBe("10m ago");
    expect(relativeTime("2026-01-01T00:09:58Z", now)).toBe("just now");
  });
  it("formats cells by key", () => {
    expect(formatCell("rss_bytes", 2048)).toBe("2.0 KiB");
    expect(formatCell("cpu_percent", 12.345)).toBe("12.3%");
    expect(formatCell("enabled", true)).toBe("yes");
    expect(formatCell("x", null)).toBe("—");
  });
});
