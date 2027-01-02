import { useState } from 'react';
import type {
  DeclarativeUINode,
  SessionPermission,
  UIArtifact,
  UIResolvedAction,
} from '../lib/types';
import { IconAlert, IconShield } from './Icons';

interface ApprovalCardsProps {
  permissions: SessionPermission[];
  artifacts: UIArtifact[];
  onRespondPermission: (permissionId: string, choiceId: string) => Promise<void>;
  onDispatchArtifactAction: (
    artifact: UIArtifact,
    nodeId: string,
    action: UIResolvedAction,
  ) => Promise<void>;
}

interface ActionBinding {
  nodeId: string;
  approvalStatus?: string;
}

function collectActionBindings(
  node: DeclarativeUINode | undefined,
  out: Map<string, ActionBinding> = new Map(),
): Map<string, ActionBinding> {
  if (!node) return out;
  const nodeId = node.id || 'root';
  if (typeof node.actionId === 'string' && node.actionId.trim()) {
    out.set(node.actionId.trim(), { nodeId });
  }
  if (node.type === 'approval' && node.props) {
    const status =
      typeof node.props.status === 'string'
        ? node.props.status.trim().toLowerCase()
        : undefined;
    const approveId = node.props.approveActionId;
    if (typeof approveId === 'string' && approveId.trim()) {
      out.set(approveId.trim(), { nodeId, approvalStatus: status });
    }
    const rejectId = node.props.rejectActionId;
    if (typeof rejectId === 'string' && rejectId.trim()) {
      out.set(rejectId.trim(), { nodeId, approvalStatus: status });
    }
  }
  if (Array.isArray(node.children)) {
    for (const child of node.children) {
      collectActionBindings(child, out);
    }
  }
  return out;
}

function collectSettledApprovalStatuses(
  node: DeclarativeUINode | undefined,
  out: string[] = [],
): string[] {
  if (!node) return out;
  if (node.type === 'approval' && node.props && typeof node.props.status === 'string') {
    const s = node.props.status.trim().toLowerCase();
    if (s && s !== 'pending') {
      out.push(s);
    }
  }
  if (Array.isArray(node.children)) {
    for (const child of node.children) {
      collectSettledApprovalStatuses(child, out);
    }
  }
  return out;
}

function extractApprovalSummary(node: DeclarativeUINode | undefined): string {
  if (!node) return '';
  if (node.props) {
    const desc =
      node.props.description ??
      node.props.detail ??
      node.props.summary ??
      node.props.text;
    if (typeof desc === 'string' && desc.trim()) {
      return desc.trim();
    }
  }
  if (Array.isArray(node.children)) {
    for (const child of node.children) {
      const nested = extractApprovalSummary(child);
      if (nested) return nested;
    }
  }
  return '';
}

export function ApprovalCards({
  permissions,
  artifacts,
  onRespondPermission,
  onDispatchArtifactAction,
}: ApprovalCardsProps) {
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const approvalArtifacts = artifacts.filter((a) =>
    (a.resolvedActions ?? []).some(
      (act) => act.target === 'approval_decision' || act.target === 'agent_reply',
    ),
  );

  if (permissions.length === 0 && approvalArtifacts.length === 0) {
    return null;
  }

  async function handlePermissionChoice(permissionId: string, choiceId: string) {
    const key = `perm:${permissionId}:${choiceId}`;
    setBusyKey(key);
    setActionError(null);
    try {
      await onRespondPermission(permissionId, choiceId);
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : 'Failed to respond to permission',
      );
    } finally {
      setBusyKey(null);
    }
  }

  async function handleArtifactAction(
    artifact: UIArtifact,
    nodeId: string,
    action: UIResolvedAction,
  ) {
    const key = `art:${artifact.id}:${action.actionId}`;
    setBusyKey(key);
    setActionError(null);
    try {
      await onDispatchArtifactAction(artifact, nodeId, action);
    } catch (err) {
      setActionError(
        err instanceof Error ? err.message : 'Failed to dispatch approval action',
      );
    } finally {
      setBusyKey(null);
    }
  }

  return (
    <div className="space-y-2.5 px-3 py-2 sm:px-5" data-testid="approval-cards">
      {actionError && (
        <div
          role="alert"
          className="flex items-center gap-2 rounded-xl border px-3 py-2 text-xs"
          style={{
            backgroundColor: 'var(--signal-red-soft)',
            borderColor: 'var(--signal-red)',
            color: 'var(--text-primary)',
          }}
        >
          <IconAlert size={14} style={{ color: 'var(--signal-red)' }} />
          <span>{actionError}</span>
        </div>
      )}

      {permissions.map((perm) => (
        <div
          key={perm.id}
          data-testid={`permission-card-${perm.id}`}
          className="rounded-2xl border p-3.5"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--accent-honey-border)',
          }}
        >
          <div className="flex items-start gap-2.5">
            <div
              className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg"
              style={{
                backgroundColor: 'var(--accent-honey-soft)',
                color: 'var(--accent-honey)',
              }}
            >
              <IconShield size={15} />
            </div>
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <span
                  className="rounded-md px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wider"
                  style={{
                    backgroundColor: 'var(--accent-honey-soft)',
                    color: 'var(--accent-honey)',
                  }}
                >
                  Approval Required
                </span>
              </div>
              <h3 className="mt-1 text-sm font-semibold m-0">{perm.title}</h3>
              {perm.detail && (
                <p
                  className="mt-1 whitespace-pre-wrap break-words text-xs leading-relaxed m-0"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  {perm.detail}
                </p>
              )}
              <div className="mt-3 flex flex-wrap gap-2">
                {perm.choices.map((choice) => {
                  const key = `perm:${perm.id}:${choice.id}`;
                  const isReject =
                    choice.kind === 'reject' ||
                    /deny|reject|never|cancel/i.test(choice.id + ' ' + choice.name);
                  const isAllow =
                    choice.kind === 'allow' ||
                    /allow|approve|once|always/i.test(choice.id + ' ' + choice.name);
                  return (
                    <button
                      key={choice.id}
                      type="button"
                      disabled={busyKey !== null}
                      onClick={() => handlePermissionChoice(perm.id, choice.id)}
                      className="rounded-xl border px-3 py-1.5 text-xs font-medium transition-opacity disabled:opacity-50 cursor-pointer"
                      style={
                        isAllow
                          ? {
                              backgroundColor: 'var(--accent-honey)',
                              borderColor: 'var(--accent-honey)',
                              color: 'var(--accent-honey-contrast)',
                            }
                          : isReject
                            ? {
                                backgroundColor: 'var(--signal-red-soft)',
                                borderColor: 'var(--signal-red)',
                                color: 'var(--text-primary)',
                              }
                            : {
                                backgroundColor: 'var(--bg-elevated)',
                                borderColor: 'var(--border-default)',
                                color: 'var(--text-primary)',
                              }
                      }
                    >
                      {busyKey === key ? 'Sending...' : choice.name}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
        </div>
      ))}

      {approvalArtifacts.map((artifact) => {
        const summary = extractApprovalSummary(artifact.tree);
        const bindings = collectActionBindings(artifact.tree);
        const settledStatuses = collectSettledApprovalStatuses(artifact.tree);
        const actions = (artifact.resolvedActions ?? []).filter((a) => {
          if (a.target !== 'approval_decision' && a.target !== 'agent_reply') {
            return false;
          }
          const binding = bindings.get(a.actionId);
          if (
            binding?.approvalStatus &&
            binding.approvalStatus !== 'pending'
          ) {
            return false;
          }
          return true;
        });
        const settledLabel =
          settledStatuses.length > 0 ? settledStatuses[0] : null;
        return (
          <div
            key={artifact.id}
            data-testid={`artifact-card-${artifact.id}`}
            className="rounded-2xl border p-3.5"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--accent-honey-border)',
            }}
          >
            <div className="flex items-start gap-2.5">
              <div
                className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg"
                style={{
                  backgroundColor: 'var(--accent-honey-soft)',
                  color: 'var(--accent-honey)',
                }}
              >
                <IconShield size={15} />
              </div>
              <div className="min-w-0 flex-1">
                <div className="flex items-center justify-between gap-2">
                  <span
                    className="rounded-md px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wider"
                    style={{
                      backgroundColor: 'var(--accent-honey-soft)',
                      color: 'var(--accent-honey)',
                    }}
                  >
                    Decision Card
                  </span>
                  <span
                    className="font-mono text-[10px]"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    rev {artifact.revision}
                  </span>
                </div>
                <h3 className="mt-1 text-sm font-semibold m-0">
                  {artifact.title}
                </h3>
                {summary && (
                  <p
                    className="mt-1 whitespace-pre-wrap break-words text-xs leading-relaxed m-0"
                    style={{ color: 'var(--text-secondary)' }}
                  >
                    {summary}
                  </p>
                )}
                {settledLabel && actions.length === 0 ? (
                  <div className="mt-3">
                    <span
                      data-testid={`artifact-settled-${artifact.id}`}
                      className="inline-flex items-center rounded-lg border px-2.5 py-1 text-xs font-semibold capitalize"
                      style={
                        settledLabel === 'approved'
                          ? {
                              backgroundColor: 'var(--status-success-soft)',
                              borderColor: 'var(--status-success)',
                              color: 'var(--status-success)',
                            }
                          : {
                              backgroundColor: 'var(--signal-red-soft)',
                              borderColor: 'var(--signal-red)',
                              color: 'var(--signal-red)',
                            }
                      }
                    >
                      {settledLabel}
                    </span>
                  </div>
                ) : (
                  <div className="mt-3 flex flex-wrap gap-2">
                    {actions.map((action) => {
                      const key = `art:${artifact.id}:${action.actionId}`;
                      const boundNodeId =
                        bindings.get(action.actionId)?.nodeId ||
                        artifact.tree?.id ||
                        'root';
                      const label = action.label || action.actionId;
                      const isReject = /reject|deny|cancel/i.test(
                        action.actionId + ' ' + label,
                      );
                      const isApprove = /approve|accept|confirm/i.test(
                        action.actionId + ' ' + label,
                      );
                      return (
                        <button
                          key={action.actionId}
                          type="button"
                          disabled={busyKey !== null}
                          onClick={() =>
                            handleArtifactAction(artifact, boundNodeId, action)
                          }
                          className="rounded-xl border px-3 py-1.5 text-xs font-medium transition-opacity disabled:opacity-50 cursor-pointer"
                          style={
                            isApprove
                              ? {
                                  backgroundColor: 'var(--accent-honey)',
                                  borderColor: 'var(--accent-honey)',
                                  color: 'var(--accent-honey-contrast)',
                                }
                              : isReject
                                ? {
                                    backgroundColor: 'var(--signal-red-soft)',
                                    borderColor: 'var(--signal-red)',
                                    color: 'var(--text-primary)',
                                  }
                                : {
                                    backgroundColor: 'var(--bg-elevated)',
                                    borderColor: 'var(--border-default)',
                                    color: 'var(--text-primary)',
                                  }
                          }
                        >
                          {busyKey === key ? 'Applying...' : label}
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            </div>
          </div>
        );
      })}
    </div>
  );
}
