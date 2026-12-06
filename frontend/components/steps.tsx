"use client";
import {
  ChevronDown,
  FileText,
  Globe,
  Hand,
  Search,
  Sparkles,
  SquareTerminal,
  X,
} from "lucide-react";
import { useState } from "react";
import type { Step } from "@/lib/api";

function StepIcon({ tool }: { tool: string }) {
  if (tool === "orbit_browser") return <Globe size={14} />;
  if (tool === "orbit_research") return <Search size={14} />;
  if (tool === "orbit_handoff") return <Hand size={14} />;
  if (tool === "terminal") return <SquareTerminal size={14} />;
  if (/file|patch/.test(tool)) return <FileText size={14} />;
  return <Sparkles size={14} />;
}

/**
 * What the agent did for a reply: one row per tool call with the browser's screenshot where there is one. While the
 * agent works (live) the newest steps show; afterwards the trail folds under the reply.
 */
export default function StepTrail({
  agentId,
  steps,
  live = false,
}: {
  agentId: string;
  steps: Step[];
  live?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [viewing, setViewing] = useState<Step | null>(null);
  const [missing, setMissing] = useState<Record<string, boolean>>({});
  if (!steps.length) return null;
  const shown = live ? steps.slice(-4) : steps;
  const shot = (step: Step) =>
    `/api/agents/${agentId}/steps/${step.id}/shot`;
  const rows = (
    <ol className="step-list">
      {shown.map((step) => (
        <li
          key={step.id}
          className={step.status === "error" ? "step failed" : "step"}
        >
          <span className="step-icon">
            <StepIcon tool={step.tool} />
          </span>
          <span className="step-summary">{step.summary}</span>
          {step.shot && !missing[step.id] && (
            <button
              type="button"
              className="step-shot"
              aria-label={`Screenshot: ${step.summary}`}
              onClick={() => setViewing(step)}
            >
              <img
                src={shot(step)}
                alt=""
                loading="lazy"
                onError={() =>
                  setMissing((current) => ({ ...current, [step.id]: true }))
                }
              />
            </button>
          )}
        </li>
      ))}
    </ol>
  );
  return (
    <div className={live ? "step-trail live" : "step-trail"}>
      {live ? (
        rows
      ) : (
        <>
          <button
            type="button"
            className="step-toggle"
            aria-expanded={open}
            onClick={() => setOpen(!open)}
          >
            {steps.length} step{steps.length === 1 ? "" : "s"}
            <ChevronDown size={14} className={open ? "open" : undefined} />
          </button>
          {open && rows}
        </>
      )}
      {viewing && (
        <div
          className="step-viewer"
          role="dialog"
          aria-label={viewing.summary}
          onClick={() => setViewing(null)}
        >
          <figure onClick={(event) => event.stopPropagation()}>
            <img src={shot(viewing)} alt={viewing.summary} />
            <figcaption>
              {viewing.summary}
              <span>{new Date(viewing.at).toLocaleTimeString()}</span>
            </figcaption>
            <button
              type="button"
              aria-label="Close screenshot"
              onClick={() => setViewing(null)}
            >
              <X size={16} />
            </button>
          </figure>
        </div>
      )}
    </div>
  );
}
