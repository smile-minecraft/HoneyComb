import { useState } from 'react';
import type {
  SubagentResultCard,
  TurnWorkGroup,
  TurnWorkStep,
} from '../lib/types';
import {
  IconAlert,
  IconCheck,
  IconChevronDown,
  IconCopy,
} from './Icons';

interface TurnWorkPanelProps {
  turn: TurnWorkGroup | null | undefined;
}

function formatDuration(ms?: number): string {
  if (!ms || ms <= 0) return '';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`;
  const minutes = Math.floor(ms / 60_000);
  const seconds = Math.round((ms % 60_000) / 1000);
  return `${minutes}m ${seconds}s`;
}

function statusColor(status?: string): string {
  if (status === 'failed') return 'var(--signal-red)';
  if (status === 'running') return 'var(--accent-honey)';
  if (status === 'cancelled') return 'var(--text-muted)';
  return 'var(--status-success)';
}

function statusLabel(status?: string): string {
  if (status === 'failed') return 'Failed';
  if (status === 'running') return 'Running';
  if (status === 'cancelled') return 'Cancelled';
  return 'Completed';
}

function CopyButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false);

  async function handleCopy() {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(text);
      } else {
        const ta = document.createElement('textarea');
        ta.value = text;
        ta.style.position = 'fixed';
        ta.style.opacity = '0';
        document.body.appendChild(ta);
        ta.select();
        document.execCommand('copy');
        document.body.removeChild(ta);
      }
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    } catch {
      // Clipboard blocked in a restricted context; ignore silently.
    }
  }

  return (
    <button
      type="button"
      onClick={handleCopy}
      className="inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-[10px] font-medium transition-colors cursor-pointer"
      style={{
        color: copied ? 'var(--status-success)' : 'var(--text-secondary)',
        backgroundColor: copied ? 'var(--status-success-soft)' : 'transparent',
      }}
      aria-label={label}
    >
      {copied ? <IconCheck size={12} /> : <IconCopy size={12} />}
      <span>{copied ? 'Copied' : 'Copy'}</span>
    </button>
  );
}

function TextBlock({ label, text }: { label: string; text: string }) {
  return (
    <div
      className="overflow-hidden rounded-lg border"
      style={{
        backgroundColor: 'var(--code-bg)',
        borderColor: 'var(--border-hairline)',
      }}
    >
      <div
        className="flex items-center justify-between gap-2 border-b px-2.5 py-1"
        style={{ borderColor: 'var(--border-hairline)' }}
      >
        <span
          className="font-mono uppercase tracking-wider text-[10px]"
          style={{ color: 'var(--text-muted)' }}
        >
          {label}
        </span>
        <CopyButton text={text} label={`Copy ${label.toLowerCase()}`} />
      </div>
      <pre className="max-h-56 overflow-auto whitespace-pre-wrap break-words px-2.5 py-2 text-[11px] leading-relaxed m-0">
        <code style={{ color: 'var(--text-primary)' }}>{text}</code>
      </pre>
    </div>
  );
}

function DiffBlock({ diff }: { diff: string }) {
  const lines = diff.split('\n');
  return (
    <div
      className="overflow-hidden rounded-lg border"
      style={{
        backgroundColor: 'var(--code-bg)',
        borderColor: 'var(--border-hairline)',
      }}
    >
      <div
        className="flex items-center justify-between gap-2 border-b px-2.5 py-1"
        style={{ borderColor: 'var(--border-hairline)' }}
      >
        <span
          className="font-mono uppercase tracking-wider text-[10px]"
          style={{ color: 'var(--text-muted)' }}
        >
          Diff
        </span>
        <CopyButton text={diff} label="Copy diff" />
      </div>
      <div className="max-h-64 overflow-auto py-1">
        {lines.map((line, index) => {
          const added = line.startsWith('+') && !line.startsWith('+++');
          const removed = line.startsWith('-') && !line.startsWith('---');
          const hunk = line.startsWith('@@');
          const color = added
            ? 'var(--status-success)'
            : removed
              ? 'var(--signal-red)'
              : hunk
                ? 'var(--status-review)'
                : 'var(--text-secondary)';
          const background = added
            ? 'var(--status-success-soft)'
            : removed
              ? 'var(--signal-red-soft)'
              : 'transparent';
          return (
            <div
              key={index}
              className="whitespace-pre px-2.5 font-mono text-[11px] leading-relaxed"
              style={{ color, backgroundColor: background }}
            >
              {line === '' ? ' ' : line}
            </div>
          );
        })}
      </div>
    </div>
  );
}

function StepDetail({ step }: { step: TurnWorkStep }) {
  const hasBody = Boolean(step.input || step.output || step.diff);
  if (!hasBody) {
    return (
      <div
        className="mt-2 rounded-lg border border-dashed px-2.5 py-2 text-[11px]"
        style={{
          borderColor: 'var(--border-hairline)',
          color: 'var(--text-muted)',
        }}
      >
        {step.detail || 'This step reported no input, output or diff.'}
      </div>
    );
  }
  return (
    <div className="mt-2 space-y-2">
      {step.detail && (
        <p
          className="m-0 whitespace-pre-wrap break-words text-[11px] leading-relaxed"
          style={{ color: 'var(--text-secondary)' }}
        >
          {step.detail}
        </p>
      )}
      {step.input && <TextBlock label="Input" text={step.input} />}
      {step.output && <TextBlock label="Output" text={step.output} />}
      {step.diff && <DiffBlock diff={step.diff} />}
    </div>
  );
}

function SubagentList({ results }: { results: SubagentResultCard[] }) {
  return (
    <ul
      data-testid="turn-work-subagents"
      className="mt-2 space-y-1.5 p-0 list-none m-0"
    >
      {results.map((result, index) => (
        <li
          key={result.runId ?? `subagent-${index}`}
          className="rounded-lg border px-2.5 py-1.5 text-[11px]"
          style={{
            backgroundColor: 'var(--bg-canvas)',
            borderColor: 'var(--border-hairline)',
          }}
        >
          <div className="flex items-center justify-between gap-2">
            <span className="truncate font-semibold">
              {result.title || result.role || 'Subagent'}
            </span>
            <span
              className="shrink-0 font-mono text-[10px]"
              style={{ color: 'var(--text-muted)' }}
            >
              {formatDuration(result.durationMs)}
            </span>
          </div>
          {result.summary && (
            <p
              className="mt-1 m-0 leading-relaxed"
              style={{ color: 'var(--text-secondary)' }}
            >
              {result.summary}
            </p>
          )}
        </li>
      ))}
    </ul>
  );
}

// TurnWorkPanel renders the collapsed action block of a turn: a capsule that
// names the duration and the step count, a list of steps once it is opened and
// the input, output and diff of a step once that step is opened.
export function TurnWorkPanel({ turn }: TurnWorkPanelProps) {
  const [expanded, setExpanded] = useState(false);
  const [openStepId, setOpenStepId] = useState<string | null>(null);

  if (!turn) return null;

  const steps = turn.steps ?? [];
  const subagentResults = turn.subagentResults ?? [];
  const stepCount = `${steps.length} ${steps.length === 1 ? 'step' : 'steps'}`;
  const duration = formatDuration(turn.durationMs);
  const title = turn.title || turn.summary || 'Turn work';
  const expandable = steps.length > 0 || subagentResults.length > 0;

  return (
    <div
      data-testid="turn-work-group"
      className="rounded-2xl border px-3 py-2"
      style={{
        backgroundColor: 'var(--bg-surface)',
        borderColor: 'var(--border-hairline)',
      }}
    >
      <button
        type="button"
        data-testid="turn-work-group-toggle"
        aria-expanded={expanded}
        disabled={!expandable}
        onClick={() => setExpanded((prev) => !prev)}
        className="flex w-full items-center gap-2 text-left cursor-pointer disabled:cursor-default"
        style={{ color: 'var(--text-primary)' }}
      >
        <IconChevronDown
          size={14}
          style={{
            color: 'var(--text-muted)',
            transform: expanded ? 'rotate(180deg)' : 'none',
            transition: 'transform 120ms ease',
          }}
        />
        <span
          className="h-1.5 w-1.5 shrink-0 rounded-full"
          style={{ backgroundColor: statusColor(turn.status) }}
        />
        <span className="min-w-0 flex-1 truncate text-[11px] font-semibold">
          {title}
        </span>
        <span
          className="shrink-0 font-mono text-[10px]"
          style={{ color: 'var(--text-muted)' }}
        >
          {stepCount}
          {duration ? ` · ${duration}` : ''}
        </span>
        <span
          className="shrink-0 rounded-md px-1.5 py-0.5 text-[10px] font-medium"
          style={{
            backgroundColor: 'var(--bg-elevated)',
            color: statusColor(turn.status),
          }}
        >
          {statusLabel(turn.status)}
        </span>
      </button>

      {expanded && (
        <>
          {steps.length > 0 && (
            <ul
              data-testid="turn-work-step-list"
              className="mt-2 space-y-1.5 p-0 list-none m-0"
            >
              {steps.map((step, index) => {
                const stepId = step.id ?? `step-${index}`;
                const open = openStepId === stepId;
                const label = step.label || step.toolName || step.kind || 'Step';
                return (
                  <li key={stepId}>
                    <button
                      type="button"
                      data-testid={`turn-work-step-toggle-${index}`}
                      aria-expanded={open}
                      onClick={() =>
                        setOpenStepId((prev) => (prev === stepId ? null : stepId))
                      }
                      className="flex w-full items-center gap-2 rounded-xl border px-2.5 py-2 text-left cursor-pointer"
                      style={{
                        backgroundColor: 'var(--bg-canvas)',
                        borderColor: step.isError
                          ? 'var(--signal-red)'
                          : 'var(--border-hairline)',
                        color: 'var(--text-primary)',
                      }}
                    >
                      {step.isError ? (
                        <IconAlert
                          size={13}
                          className="shrink-0"
                          style={{ color: 'var(--signal-red)' }}
                        />
                      ) : (
                        <span
                          className="h-1.5 w-1.5 shrink-0 rounded-full"
                          style={{ backgroundColor: statusColor(step.status) }}
                        />
                      )}
                      <span className="min-w-0 flex-1 truncate text-[11px] font-medium">
                        {label}
                      </span>
                      {step.toolName && (
                        <span
                          className="hidden shrink-0 truncate font-mono text-[10px] sm:inline"
                          style={{ color: 'var(--text-muted)' }}
                        >
                          {step.toolName}
                        </span>
                      )}
                      {step.filePath && (
                        <span
                          className="hidden shrink-0 truncate font-mono text-[10px] md:inline"
                          style={{ color: 'var(--text-muted)' }}
                        >
                          {step.filePath}
                        </span>
                      )}
                      <span
                        className="shrink-0 font-mono text-[10px]"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        {formatDuration(step.durationMs)}
                      </span>
                      <IconChevronDown
                        size={12}
                        style={{
                          color: 'var(--text-muted)',
                          transform: open ? 'rotate(180deg)' : 'none',
                          transition: 'transform 120ms ease',
                        }}
                      />
                    </button>
                    {open && (
                      <div data-testid={`turn-work-step-detail-${index}`}>
                        <StepDetail step={step} />
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
          {subagentResults.length > 0 && (
            <SubagentList results={subagentResults} />
          )}
        </>
      )}
    </div>
  );
}
