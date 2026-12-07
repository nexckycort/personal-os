import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { DataView, findRows, Table } from "./DataView";

describe("DataView", () => {
  it("finds the main list in an output", () => {
    expect(findRows({ total: 2, processes: [{ pid: 1 }, { pid: 2 }] })?.key).toBe("processes");
    expect(findRows({ a: 1 })).toBeNull();
  });

  it("renders objects as key/value pairs", () => {
    render(<DataView data={{ hostname: "box", memory_total_bytes: 1024 }} />);
    expect(screen.getByText("Hostname")).toBeTruthy();
    expect(screen.getByText("1.0 KiB")).toBeTruthy();
  });

  it("filters and sorts tables", () => {
    const rows = [
      { pid: 1, name: "init", cpu_percent: 0.1 },
      { pid: 20, name: "firefox", cpu_percent: 30 },
      { pid: 3, name: "bash", cpu_percent: 2 },
    ];
    const { container } = render(<Table rows={rows} />);
    fireEvent.change(screen.getByLabelText("Filter rows"), { target: { value: "fire" } });
    expect(container.querySelectorAll("tbody tr").length).toBe(1);
    fireEvent.change(screen.getByLabelText("Filter rows"), { target: { value: "" } });
    fireEvent.click(screen.getByText("Cpu percent"));
    const first = container.querySelector("tbody tr td");
    expect(first?.textContent).toBe("20");
  });
});
