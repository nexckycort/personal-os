import { useState } from "react";
import { useActionQuery, useExecute, useActionInfo, isUsable } from "../api/hooks";
import { Table } from "../components/DataView";
import { ErrorNote, PageHeader, Panel, Spinner, Unavailable } from "../components/ui";

interface Unit {
  unit: string;
  load: string;
  active: string;
  sub: string;
  description: string;
  [k: string]: unknown;
}

export function Services() {
  const [scope, setScope] = useState<"user" | "system">("user");
  const q = useActionQuery<{ scope: string; units: Unit[] }>("services.list", { scope });
  const [logsFor, setLogsFor] = useState<string | null>(null);
  const logs = useActionQuery<Record<string, unknown>>("services.logs", { name: logsFor ?? "x", scope, lines: 200 }, { enabled: logsFor != null });
  const run = useExecute();
  const [err, setErr] = useState<unknown>(null);
  const canWrite = isUsable(useActionInfo("services.restart").action);

  const act = async (verb: "start" | "stop" | "restart", unit: string) => {
    setErr(null);
    try {
      await run(`services.${verb}`, { name: unit, scope });
      q.refetch();
    } catch (e) {
      setErr(e);
    }
  };

  return (
    <div>
      <PageHeader
        title="Services"
        subtitle="systemd units"
        actions={
          <div role="tablist" className="flex gap-1">
            {(["user", "system"] as const).map((s) => (
              <button key={s} role="tab" aria-selected={scope === s} className={scope === s ? "btn btn-primary" : "btn"} onClick={() => setScope(s)}>
                {s}
              </button>
            ))}
          </div>
        }
      />
      {err != null && <div className="mb-2"><ErrorNote error={err} /></div>}
      <Panel>
        {q.isLoading && <Spinner />}
        {q.error && <ErrorNote error={q.error} />}
        {!q.usable && !q.isLoading && <Unavailable id="services.list" reason={q.action?.availability.reason} />}
        {q.data && (
          <Table
            rows={q.data.units}
            columns={["unit", "active", "sub", "description"]}
            rowKey={(r) => String(r.unit)}
            actions={(r) => (
              <span className="inline-flex gap-1">
                <button className="btn" onClick={() => setLogsFor(String(r.unit))}>
                  Logs
                </button>
                {canWrite &&
                  (["start", "stop", "restart"] as const).map((v) => (
                    <button key={v} className="btn" onClick={() => act(v, String(r.unit))}>
                      {v}
                    </button>
                  ))}
              </span>
            )}
          />
        )}
      </Panel>
      {logsFor && (
        <Panel className="mt-3" title={`Logs · ${logsFor}`} actions={<button className="btn" onClick={() => setLogsFor(null)}>Close</button>}>
          {logs.isLoading && <Spinner />}
          {logs.error && <ErrorNote error={logs.error} />}
          {logs.data && <LogLines data={logs.data} />}
        </Panel>
      )}
    </div>
  );
}

function LogLines({ data }: { data: Record<string, unknown> }) {
  const list = (Object.values(data).find(Array.isArray) as unknown[] | undefined) ?? [];
  return (
    <pre className="max-h-96 overflow-auto whitespace-pre-wrap font-mono text-[11px] leading-relaxed">
      {list.map((l) => (typeof l === "string" ? l : (l as Record<string, unknown>).message ?? JSON.stringify(l))).join("\n") || "no entries"}
    </pre>
  );
}
