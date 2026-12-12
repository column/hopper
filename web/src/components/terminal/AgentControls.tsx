import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { type Agent, type AgentState, type Role, restartTask, switchAgent } from "~/api/client";
import { keys } from "~/api/queries";
import { modelOptions } from "./models";

const DEFAULT = "__default";

const stateWords: Record<AgentState, string> = {
  starting: "starting",
  working: "working",
  idle: "idle",
  stopped: "stopped",
  gave_up: "stopped after failing to start",
};

interface Props {
  taskId: string;
  role: Role;
  agent: Agent | undefined;
  harnesses: string[];
  models: Record<string, string[]>;
}

// AgentControls sits beside an agent's terminal tab: who the agent is, and
// switching it to another harness or model, or restarting the task's agents.
export function AgentControls({ taskId, role, agent, harnesses, models }: Props) {
  const client = useQueryClient();
  const [mode, setMode] = useState<"switch" | "restart" | null>(null);
  const [harness, setHarness] = useState(agent?.harness ?? harnesses[0] ?? "");
  const [model, setModel] = useState("");
  const [sending, setSending] = useState(false);
  const [error, setError] = useState("");

  const act = async (call: () => Promise<unknown>) => {
    setSending(true);
    setError("");
    try {
      await call();
      setMode(null);
      void client.invalidateQueries({ queryKey: keys.view });
      void client.invalidateQueries({ queryKey: keys.task(taskId) });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSending(false);
    }
  };

  const open = (m: "switch" | "restart") => {
    setHarness(agent?.harness ?? harnesses[0] ?? "");
    setModel(agent?.model ?? "");
    setError("");
    setMode(m);
  };

  return (
    <div className="flex min-w-0 flex-wrap items-center justify-end gap-2 text-meta text-muted-foreground">
      {mode === null && (
        <>
          {agent && <span className="truncate">{[agent.harness, agent.model, stateWords[agent.state] ?? agent.state].filter(Boolean).join(" · ")}</span>}
          <Button type="button" size="xs" variant="ghost" onClick={() => open("switch")}>
            Switch
          </Button>
          <Button type="button" size="xs" variant="ghost" onClick={() => open("restart")}>
            Restart
          </Button>
        </>
      )}
      {mode === "switch" && (
        <form
          className="flex flex-wrap items-center justify-end gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            void act(() => switchAgent(taskId, role, harness, model.trim()));
          }}
        >
          <span>The {role === "main" ? "coder" : "reviewer"} starts again from the brief, on</span>
          {harnesses.map((h) => (
            <Button
              key={h}
              type="button"
              size="xs"
              variant="muted"
              aria-pressed={h === harness}
              className={cn(h === harness && "bg-gray-100 text-foreground dark:bg-white/[0.07]")}
              onClick={() => {
                setHarness(h);
                setModel(h === agent?.harness ? (agent?.model ?? "") : "");
              }}
            >
              {h}
            </Button>
          ))}
          <ModelPicker options={modelOptions(models[harness], model)} value={model} onChange={setModel} />
          <Button type="submit" size="xs" disabled={sending || !harness}>
            Switch
          </Button>
          <Button type="button" size="xs" variant="ghost" onClick={() => setMode(null)}>
            Cancel
          </Button>
        </form>
      )}
      {mode === "restart" && (
        <>
          <span>Stop the task's agents and start them again from the brief, changing nothing</span>
          <Button type="button" size="xs" disabled={sending} onClick={() => void act(() => restartTask(taskId))}>
            Restart
          </Button>
          <Button type="button" size="xs" variant="ghost" onClick={() => setMode(null)}>
            Cancel
          </Button>
        </>
      )}
      {error && <span className="truncate text-red-600 dark:text-red-400">{error}</span>}
    </div>
  );
}

function ModelPicker({ options, value, onChange }: { options: string[] | null; value: string; onChange: (model: string) => void }) {
  if (!options) {
    return <Input inputSize="sm" className="h-6 w-36 px-2 text-xs" placeholder="default model" value={value} onChange={(e) => onChange(e.target.value)} />;
  }
  return (
    <Select value={value || DEFAULT} onValueChange={(v) => onChange(v === DEFAULT ? "" : v)}>
      <SelectTrigger size="sm" variant="outline" aria-label="Model" className="h-6 min-w-36 px-2 text-xs font-normal">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {options.map((o) => (
          <SelectItem key={o || DEFAULT} value={o || DEFAULT}>
            {o || "default model"}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
