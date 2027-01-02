import { useMemo, useState } from 'react';
import type { GatewayClient } from '../lib/gateway';
import type { Project, WorkDetail, WorkItem } from '../lib/types';
import {
  IconCheck,
  IconClose,
  IconGitBranch,
  IconKanban,
  IconRefresh,
  IconShield,
} from './Icons';

interface KanbanViewProps {
  gateway: GatewayClient;
  projects: Project[];
  activeProjectId: string | null;
  workItems: WorkItem[];
  loading: boolean;
  error: string | null;
  onRefresh: () => void;
}

interface ColumnDef {
  id: string;
  label: string;
  dotColor: string;
}

const COLUMNS: ColumnDef[] = [
  { id: 'open', label: 'Open', dotColor: 'var(--text-muted)' },
  { id: 'in_progress', label: 'In Progress', dotColor: 'var(--accent-honey)' },
  { id: 'review', label: 'Review', dotColor: 'var(--status-review)' },
  { id: 'blocked', label: 'Blocked', dotColor: 'var(--signal-red)' },
  { id: 'done', label: 'Done', dotColor: 'var(--status-success)' },
];

function normalizeStatus(status: string): string | null {
  const s = (status || '').trim().toLowerCase();
  if (s === 'cancelled' || s === 'canceled') return null;
  if (COLUMNS.some((c) => c.id === s)) return s;
  if (s === 'todo' || s === 'queued' || s === 'pending') return 'open';
  if (s === 'running' || s === 'active') return 'in_progress';
  if (s === 'reviewing') return 'review';
  if (s === 'completed' || s === 'closed') return 'done';
  return 'open';
}

function priorityStyle(priority?: string): {
  bg: string;
  fg: string;
  label: string;
} {
  const p = (priority || 'medium').toLowerCase();
  if (p === 'p0' || p === 'critical' || p === 'urgent') {
    return { bg: 'var(--signal-red-soft)', fg: 'var(--signal-red)', label: p.toUpperCase() };
  }
  if (p === 'p1' || p === 'high') {
    return {
      bg: 'var(--accent-honey-soft)',
      fg: 'var(--accent-honey)',
      label: p.toUpperCase(),
    };
  }
  if (p === 'p2' || p === 'medium') {
    return {
      bg: 'var(--status-review-soft)',
      fg: 'var(--status-review)',
      label: p.toUpperCase(),
    };
  }
  return {
    bg: 'var(--bg-elevated)',
    fg: 'var(--text-muted)',
    label: p.toUpperCase(),
  };
}

function extractWorkFromDetail(
  fallback: WorkItem,
  detail: WorkDetail | null,
): WorkItem {
  if (!detail) return fallback;
  if (detail.work && detail.work.workId) {
    return { ...fallback, ...detail.work };
  }
  return {
    ...fallback,
    title: detail.title ?? fallback.title,
    status: detail.status ?? fallback.status,
    priority: detail.priority ?? fallback.priority,
    owner: detail.owner ?? fallback.owner,
    objective: detail.objective ?? fallback.objective,
    acceptance: detail.acceptance ?? fallback.acceptance,
    scopePaths: detail.scopePaths ?? fallback.scopePaths,
    risk: detail.risk ?? fallback.risk,
    branchName: detail.branchName ?? fallback.branchName,
    dependsOn: detail.dependsOn ?? fallback.dependsOn,
    createdAt: detail.createdAt ?? fallback.createdAt,
    updatedAt: detail.updatedAt ?? fallback.updatedAt,
  };
}

export function KanbanView({
  gateway,
  projects,
  activeProjectId,
  workItems,
  loading,
  error,
  onRefresh,
}: KanbanViewProps) {
  const [query, setQuery] = useState('');
  const [mobileColumn, setMobileColumn] = useState<string>('all');
  const [selectedItem, setSelectedItem] = useState<WorkItem | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);

  const projectNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of projects) {
      map.set(p.id, p.name);
    }
    return map;
  }, [projects]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return workItems.filter((item) => {
      if (normalizeStatus(item.status) === null) return false;
      if (activeProjectId && item.projectId !== activeProjectId) return false;
      if (!q) return true;
      return (
        item.title.toLowerCase().includes(q) ||
        item.workId.toLowerCase().includes(q) ||
        (item.objective ?? '').toLowerCase().includes(q) ||
        (item.owner ?? '').toLowerCase().includes(q)
      );
    });
  }, [workItems, activeProjectId, query]);

  const grouped = useMemo(() => {
    const map = new Map<string, WorkItem[]>();
    for (const col of COLUMNS) {
      map.set(col.id, []);
    }
    for (const item of filtered) {
      const colId = normalizeStatus(item.status);
      if (colId) {
        map.get(colId)?.push(item);
      }
    }
    return map;
  }, [filtered]);

  async function openDetail(item: WorkItem) {
    setSelectedItem(item);
    setDetailLoading(true);
    try {
      const detail = await gateway.getWork(item.workId);
      setSelectedItem((current) =>
        current && current.workId === item.workId
          ? extractWorkFromDetail(item, detail)
          : current,
      );
    } catch {
      // Keep the list snapshot if work.get fails.
    } finally {
      setDetailLoading(false);
    }
  }

  return (
    <div className="relative flex min-h-0 flex-1 flex-col" data-testid="kanban-view">
      {/* Toolbar */}
      <div
        className="flex flex-wrap items-center justify-between gap-2.5 border-b px-4 py-3 sm:px-6"
        style={{
          backgroundColor: 'var(--bg-canvas)',
          borderColor: 'var(--border-hairline)',
        }}
      >
        <div className="flex items-center gap-2.5">
          <IconKanban size={17} style={{ color: 'var(--accent-honey)' }} />
          <h2 className="text-sm font-semibold m-0">Task Board</h2>
          <span
            className="rounded-full px-2 py-0.5 font-mono text-[11px]"
            style={{
              backgroundColor: 'var(--bg-surface)',
              color: 'var(--text-muted)',
            }}
          >
            {filtered.length}
          </span>
        </div>

        <div className="flex items-center gap-2">
          <input
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Filter tasks..."
            data-testid="kanban-search-input"
            className="w-36 sm:w-52 rounded-xl border px-3 py-1.5 text-xs outline-none"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-default)',
              color: 'var(--text-primary)',
            }}
          />
          <button
            type="button"
            onClick={onRefresh}
            disabled={loading}
            className="inline-flex items-center gap-1.5 rounded-xl border px-2.5 py-1.5 text-xs font-medium cursor-pointer disabled:opacity-50"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-default)',
              color: 'var(--text-secondary)',
            }}
            aria-label="Refresh tasks"
          >
            <IconRefresh size={14} />
            <span className="hidden sm:inline">Refresh</span>
          </button>
        </div>
      </div>

      {/* The remote allow-list of a paired device reads work.list and work.get and
          refuses work.create and work.update, so the board stays a read model. */}
      <div
        data-testid="kanban-readonly-notice"
        className="flex items-center gap-2 border-b px-4 py-2 text-[11px] sm:px-6"
        style={{
          backgroundColor: 'var(--bg-sidebar)',
          borderColor: 'var(--border-hairline)',
          color: 'var(--text-secondary)',
        }}
      >
        <IconShield
          size={13}
          className="shrink-0"
          style={{ color: 'var(--text-muted)' }}
        />
        <span>
          Read-only view on this device. Creating and moving cards stays on the
          host.
        </span>
      </div>

      {/* Mobile column pills */}
      <div
        className="flex items-center gap-1.5 overflow-x-auto border-b px-3 py-2 md:hidden"
        style={{
          backgroundColor: 'var(--bg-sidebar)',
          borderColor: 'var(--border-hairline)',
        }}
      >
        <button
          type="button"
          onClick={() => setMobileColumn('all')}
          className="shrink-0 rounded-full border px-3 py-1 text-xs font-medium cursor-pointer"
          style={
            mobileColumn === 'all'
              ? {
                  backgroundColor: 'var(--accent-honey-soft)',
                  borderColor: 'var(--accent-honey-border)',
                  color: 'var(--accent-honey)',
                }
              : {
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-hairline)',
                  color: 'var(--text-secondary)',
                }
          }
        >
          All ({filtered.length})
        </button>
        {COLUMNS.map((col) => {
          const count = grouped.get(col.id)?.length ?? 0;
          const active = mobileColumn === col.id;
          return (
            <button
              key={col.id}
              type="button"
              onClick={() => setMobileColumn(col.id)}
              className="shrink-0 inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium cursor-pointer"
              style={
                active
                  ? {
                      backgroundColor: 'var(--accent-honey-soft)',
                      borderColor: 'var(--accent-honey-border)',
                      color: 'var(--accent-honey)',
                    }
                  : {
                      backgroundColor: 'var(--bg-surface)',
                      borderColor: 'var(--border-hairline)',
                      color: 'var(--text-secondary)',
                    }
              }
            >
              <span
                className="h-1.5 w-1.5 rounded-full"
                style={{ backgroundColor: col.dotColor }}
              />
              <span>
                {col.label} ({count})
              </span>
            </button>
          );
        })}
      </div>

      {error && (
        <div
          className="mx-4 mt-3 rounded-xl border px-3.5 py-2.5 text-xs"
          style={{
            backgroundColor: 'var(--signal-red-soft)',
            borderColor: 'var(--signal-red)',
            color: 'var(--text-primary)',
          }}
        >
          {error}
        </div>
      )}

      {/* Board columns */}
      <div className="flex-1 overflow-auto p-3 sm:p-5">
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3 xl:grid-cols-5">
          {COLUMNS.filter(
            (col) => mobileColumn === 'all' || mobileColumn === col.id,
          ).map((col) => {
            const items = grouped.get(col.id) ?? [];
            return (
              <section
                key={col.id}
                data-testid={`kanban-col-${col.id}`}
                className="flex flex-col rounded-2xl border p-3"
                style={{
                  backgroundColor: 'var(--bg-sidebar)',
                  borderColor: 'var(--border-hairline)',
                }}
              >
                <div className="mb-3 flex items-center justify-between px-1">
                  <div className="flex items-center gap-2">
                    <span
                      className="h-2 w-2 rounded-full"
                      style={{ backgroundColor: col.dotColor }}
                    />
                    <h3 className="text-xs font-semibold uppercase tracking-wider m-0">
                      {col.label}
                    </h3>
                  </div>
                  <span
                    className="rounded-md px-1.5 py-0.5 font-mono text-[11px]"
                    style={{
                      backgroundColor: 'var(--bg-surface)',
                      color: 'var(--text-muted)',
                    }}
                  >
                    {items.length}
                  </span>
                </div>

                <div className="space-y-2.5">
                  {items.length === 0 ? (
                    <div
                      className="rounded-xl border border-dashed px-3 py-5 text-center text-[11px]"
                      style={{
                        borderColor: 'var(--border-hairline)',
                        color: 'var(--text-muted)',
                      }}
                    >
                      No tasks
                    </div>
                  ) : (
                    items.map((item) => {
                      const pStyle = priorityStyle(item.priority);
                      return (
                        <button
                          key={item.workId}
                          type="button"
                          onClick={() => void openDetail(item)}
                          data-testid={`work-card-${item.workId}`}
                          className="w-full rounded-xl border p-3 text-left transition-colors cursor-pointer"
                          style={{
                            backgroundColor: 'var(--bg-surface)',
                            borderColor: 'var(--border-hairline)',
                            color: 'var(--text-primary)',
                          }}
                        >
                          <div className="mb-1.5 flex items-center justify-between gap-2">
                            <span
                              className="rounded px-1.5 py-0.5 font-mono text-[10px] font-semibold"
                              style={{
                                backgroundColor: pStyle.bg,
                                color: pStyle.fg,
                              }}
                            >
                              {pStyle.label}
                            </span>
                            {item.workType && (
                              <span
                                className="truncate font-mono text-[10px]"
                                style={{ color: 'var(--text-muted)' }}
                              >
                                {item.workType}
                              </span>
                            )}
                          </div>

                          <div className="text-xs font-semibold leading-snug line-clamp-2">
                            {item.title}
                          </div>

                          {item.objective && (
                            <p
                              className="mt-1 text-[11px] leading-relaxed line-clamp-2 m-0"
                              style={{ color: 'var(--text-secondary)' }}
                            >
                              {item.objective}
                            </p>
                          )}

                          <div
                            className="mt-2.5 flex items-center justify-between gap-2 text-[10px]"
                            style={{ color: 'var(--text-muted)' }}
                          >
                            <span className="truncate">
                              {item.owner ||
                                projectNames.get(item.projectId) ||
                                'Unassigned'}
                            </span>
                            {item.branchName && (
                              <span className="inline-flex items-center gap-1 truncate font-mono">
                                <IconGitBranch size={11} />
                                <span className="truncate">{item.branchName}</span>
                              </span>
                            )}
                          </div>
                        </button>
                      );
                    })
                  )}
                </div>
              </section>
            );
          })}
        </div>
      </div>

      {/* Card Detail Modal / Drawer */}
      {selectedItem && (
        <div
          className="fixed inset-0 z-40 flex items-end justify-end bg-black/50 sm:items-stretch"
          onClick={() => setSelectedItem(null)}
          data-testid="work-detail-backdrop"
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-label="Task details"
            data-testid="work-detail-drawer"
            onClick={(e) => e.stopPropagation()}
            className="flex max-h-[85vh] w-full flex-col rounded-t-2xl border sm:max-h-full sm:max-w-md sm:rounded-none sm:rounded-l-2xl"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-default)',
              boxShadow: 'var(--shadow-elevated)',
            }}
          >
            <div
              className="flex items-start justify-between gap-3 border-b px-5 py-4"
              style={{ borderColor: 'var(--border-hairline)' }}
            >
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <span
                    className="rounded px-1.5 py-0.5 font-mono text-[10px] font-semibold uppercase"
                    style={{
                      backgroundColor: 'var(--accent-honey-soft)',
                      color: 'var(--accent-honey)',
                    }}
                  >
                    {selectedItem.status}
                  </span>
                  {selectedItem.priority && (
                    <span
                      className="rounded px-1.5 py-0.5 font-mono text-[10px]"
                      style={{
                        backgroundColor: priorityStyle(selectedItem.priority).bg,
                        color: priorityStyle(selectedItem.priority).fg,
                      }}
                    >
                      {priorityStyle(selectedItem.priority).label}
                    </span>
                  )}
                </div>
                <h3
                  className="mt-2 text-base font-semibold leading-snug m-0"
                  data-testid="work-detail-title"
                >
                  {selectedItem.title}
                </h3>
              </div>
              <button
                type="button"
                onClick={() => setSelectedItem(null)}
                data-testid="work-detail-close"
                className="rounded-lg p-1.5 cursor-pointer"
                style={{ color: 'var(--text-secondary)' }}
                aria-label="Close task detail"
              >
                <IconClose size={17} />
              </button>
            </div>

            <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4 text-xs">
              {detailLoading && (
                <div style={{ color: 'var(--text-muted)' }}>
                  Loading latest details...
                </div>
              )}

              {selectedItem.objective && (
                <div>
                  <div
                    className="mb-1 text-[11px] font-semibold uppercase tracking-wider"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    Objective
                  </div>
                  <p
                    className="whitespace-pre-wrap leading-relaxed m-0"
                    style={{ color: 'var(--text-primary)' }}
                  >
                    {selectedItem.objective}
                  </p>
                </div>
              )}

              <div
                className="grid grid-cols-2 gap-3 rounded-xl border p-3"
                style={{
                  backgroundColor: 'var(--bg-sidebar)',
                  borderColor: 'var(--border-hairline)',
                }}
              >
                <div>
                  <div
                    className="text-[10px] uppercase tracking-wider"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    Project
                  </div>
                  <div className="mt-0.5 font-medium">
                    {projectNames.get(selectedItem.projectId) ||
                      selectedItem.projectId}
                  </div>
                </div>
                <div>
                  <div
                    className="text-[10px] uppercase tracking-wider"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    Owner
                  </div>
                  <div className="mt-0.5 font-medium">
                    {selectedItem.owner || 'Unassigned'}
                  </div>
                </div>
                {selectedItem.branchName && (
                  <div className="col-span-2">
                    <div
                      className="text-[10px] uppercase tracking-wider"
                      style={{ color: 'var(--text-muted)' }}
                    >
                      Branch
                    </div>
                    <div className="mt-0.5 font-mono text-[11px]">
                      {selectedItem.branchName}
                    </div>
                  </div>
                )}
                {selectedItem.risk && (
                  <div className="col-span-2">
                    <div
                      className="text-[10px] uppercase tracking-wider"
                      style={{ color: 'var(--text-muted)' }}
                    >
                      Risk
                    </div>
                    <div className="mt-0.5">{selectedItem.risk}</div>
                  </div>
                )}
              </div>

              {selectedItem.acceptance && selectedItem.acceptance.length > 0 && (
                <div>
                  <div
                    className="mb-1.5 text-[11px] font-semibold uppercase tracking-wider"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    Acceptance Criteria
                  </div>
                  <ul className="space-y-1.5 p-0 list-none m-0">
                    {selectedItem.acceptance.map((crit, idx) => (
                      <li
                        key={idx}
                        className="flex items-start gap-2 rounded-lg border px-2.5 py-2"
                        style={{
                          backgroundColor: 'var(--bg-canvas)',
                          borderColor: 'var(--border-hairline)',
                        }}
                      >
                        <IconCheck
                          size={13}
                          className="mt-0.5 shrink-0"
                          style={{ color: 'var(--status-success)' }}
                        />
                        <span>{crit}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              {selectedItem.scopePaths && selectedItem.scopePaths.length > 0 && (
                <div>
                  <div
                    className="mb-1.5 text-[11px] font-semibold uppercase tracking-wider"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    Scope Paths
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {selectedItem.scopePaths.map((p) => (
                      <span
                        key={p}
                        className="rounded-md border px-2 py-0.5 font-mono text-[11px]"
                        style={{
                          backgroundColor: 'var(--bg-canvas)',
                          borderColor: 'var(--border-hairline)',
                          color: 'var(--text-secondary)',
                        }}
                      >
                        {p}
                      </span>
                    ))}
                  </div>
                </div>
              )}

              <div
                className="border-t pt-3 font-mono text-[10px]"
                style={{
                  borderColor: 'var(--border-hairline)',
                  color: 'var(--text-muted)',
                }}
              >
                ID: {selectedItem.workId}
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
