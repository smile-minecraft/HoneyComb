// Magpie gateway plugin entry for the embedded Sobek sandbox.
// The host calls the script with host and register only: no Node.js globals,
// no fetch and no timers exist inside the sandbox.

var SURFACE_ID = "magpie-surface";

function trimText(value) {
  if (typeof value !== "string") {
    return "";
  }
  return value.replace(/^\s+|\s+$/g, "");
}

function countList(value) {
  return Object.prototype.toString.call(value) === "[object Array]" ? value.length : 0;
}

function statusText(status) {
  var key = trimText(status);
  if (key === "online") {
    return "online";
  }
  if (key === "key_held") {
    return "key held";
  }
  if (key === "offline") {
    return "offline";
  }
  return "unknown";
}

function countOrList(value) {
  if (typeof value === "number" && isFinite(value)) {
    return value;
  }
  if (value !== null && typeof value === "object" && !Array.isArray(value)) {
    return Object.keys(value).length;
  }
  return countList(value);
}

function summarize(payload) {
  var data = payload && typeof payload === "object" ? payload : {};
  return {
    status: trimText(data.status) || "unknown",
    models: countOrList(data.models),
    groups: countOrList(data.groups),
    quotas: countOrList(data.quotas),
    fallbacks: countOrList(data.fallbacks),
    updatedAt: trimText(data.updatedAt)
  };
}

function buildStatus(payload) {
  var summary = summarize(payload);
  return {
    command: "magpie.status",
    status: summary.status,
    statusText: statusText(summary.status),
    models: summary.models,
    groups: summary.groups,
    quotas: summary.quotas,
    fallbacks: summary.fallbacks,
    updatedAt: summary.updatedAt
  };
}

function buildRefresh() {
  return {
    command: "magpie.quotas.refresh",
    refresh: true,
    keptOnly: true
  };
}

function onCommand(name, payload) {
  if (trimText(name) === "magpie.quotas.refresh") {
    return buildRefresh();
  }
  return buildStatus(payload);
}

function onRender(surfaceId, payload) {
  var summary = summarize(payload);
  return {
    id: SURFACE_ID,
    type: "stack",
    props: { gap: 8, orientation: "vertical" },
    children: [
      {
        id: "magpie-title",
        type: "badge",
        text: "Magpie Gateway"
      },
      {
        id: "magpie-gateway-status",
        type: "badge",
        text: "Gateway: " + statusText(summary.status),
        props: { tone: summary.status === "online" ? "ok" : "warn" }
      },
      {
        id: "magpie-model-summary",
        type: "badge",
        text: "Models: " + summary.models + ", route groups: " + summary.groups
      },
      {
        id: "magpie-quota-summary",
        type: "badge",
        text: "Quota entries: " + summary.quotas
      },
      {
        id: "magpie-fallback-summary",
        type: "badge",
        text: "Fallback routes: " + summary.fallbacks
      },
      {
        id: "magpie-updated-at",
        type: "badge",
        text: summary.updatedAt === "" ? "Updated: not reported" : "Updated: " + summary.updatedAt
      }
    ]
  };
}

function onQuotaUpdated(payload) {
  var summary = summarize(payload);
  return {
    handled: "quota.updated",
    status: summary.status,
    quotas: summary.quotas,
    updatedAt: summary.updatedAt
  };
}

register({
  onCommand: onCommand,
  onRender: onRender,
  onQuotaUpdated: onQuotaUpdated
});
