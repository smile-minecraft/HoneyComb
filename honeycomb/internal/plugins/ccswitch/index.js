// CC Switch plugin entry script for the HoneyComb sobek sandbox.
//
// The sandbox shadows every escape hatch (require, module, process, console)
// and hands the script only `host` and `register`. This file therefore stays
// a plain script: it declares the entry points the host resolves
// (`onCommand` and `onRender`) and never mutates shared state.
//
// Every string this file produces is plain ASCII: the declarative UI contract
// rejects system emoji, and no credential may ever be rendered.

var PLUGIN_ID = "cc-switch";

var SUPPORTED_COMMANDS = [
  "cc-switch.inspect",
  "cc-switch.export",
  "cc-switch.policy"
];

var POLICIES = ["direct_key", "oauth_direct_and_acp", "acp_only"];

var plugin = {
  id: PLUGIN_ID,
  title: "CC Switch",
  surfaces: ["cc-switch-surface"],
  commands: SUPPORTED_COMMANDS,
  policies: POLICIES
};

function readString(value, fallback) {
  if (typeof value === "string") {
    var trimmed = value.replace(/^\s+|\s+$/g, "");
    if (trimmed !== "") {
      return trimmed;
    }
  }
  return fallback;
}

function readCount(value) {
  if (typeof value === "number" && isFinite(value) && value >= 0) {
    return Math.floor(value);
  }
  return 0;
}

function readList(value) {
  if (Object.prototype.toString.call(value) === "[object Array]") {
    return value;
  }
  return [];
}

// summarize reduces a snapshot payload to the counters the host exposes to the
// operator. It never copies a credential, only counts and masked labels.
function summarize(input) {
  var source = {};
  if (input && typeof input === "object") {
    source = input.snapshot && typeof input.snapshot === "object" ? input.snapshot : input;
  }
  return {
    pluginId: PLUGIN_ID,
    totalProviders: readCount(source.totalProviders),
    importableCount: readCount(source.importableCount),
    oauthDirectAndAcpCount: readCount(source.oauthDirectAndAcpCount),
    acpOnlyCount: readCount(source.acpOnlyCount),
    failoverQueueCount: readCount(source.failoverQueueCount),
    liveConfigsPresent: readCount(source.liveConfigsPresent),
    warnings: readList(source.warnings).length
  };
}

function providerLabel(candidate, index) {
  if (!candidate || typeof candidate !== "object") {
    return "provider " + index + ": unreadable entry";
  }
  var appType = readString(candidate.appType, "unknown");
  var name = readString(candidate.name, readString(candidate.providerId, "unnamed"));
  var policy = readString(candidate.policy, "acp_only");
  var masked = readString(candidate.maskedKey, "");
  var suffix = masked === "" ? "" : " key " + masked;
  return appType + " / " + name + ": " + policy + suffix;
}

function providerNodes(input) {
  var source = {};
  if (input && typeof input === "object") {
    source = input.snapshot && typeof input.snapshot === "object" ? input.snapshot : input;
  }
  var candidates = readList(source.candidates);
  var limit = candidates.length;
  if (limit > 32) {
    limit = 32;
  }
  var nodes = [];
  var index;
  for (index = 0; index < limit; index += 1) {
    nodes.push({
      id: PLUGIN_ID + ".providers." + index,
      type: "badge",
      text: providerLabel(candidates[index], index)
    });
  }
  if (candidates.length > limit) {
    nodes.push({
      id: PLUGIN_ID + ".providers.more",
      type: "badge",
      text: "and " + (candidates.length - limit) + " more providers"
    });
  }
  return nodes;
}

function liveNodes(input) {
  var source = {};
  if (input && typeof input === "object") {
    source = input.snapshot && typeof input.snapshot === "object" ? input.snapshot : input;
  }
  var report = source.liveConfigs && typeof source.liveConfigs === "object" ? source.liveConfigs : {};
  var configs = readList(report.configs);
  var nodes = [];
  var index;
  for (index = 0; index < configs.length; index += 1) {
    var config = configs[index] && typeof configs[index] === "object" ? configs[index] : {};
    var appType = readString(config.appType, "unknown");
    var state = "unreadable";
    if (config.error !== undefined && config.error !== null && config.error !== "") {
      state = "unreadable";
    } else if (config.exists === true) {
      state = "present";
    } else {
      state = "missing";
    }
    nodes.push({
      id: PLUGIN_ID + ".live." + index,
      type: "badge",
      text: appType + " live config: " + state
    });
  }
  return nodes;
}

function warningNodes(input) {
  var source = {};
  if (input && typeof input === "object") {
    source = input.snapshot && typeof input.snapshot === "object" ? input.snapshot : input;
  }
  var warnings = readList(source.warnings);
  var nodes = [];
  var index;
  for (index = 0; index < warnings.length && index < 16; index += 1) {
    nodes.push({
      id: PLUGIN_ID + ".warning." + index,
      type: "badge",
      text: readString(warnings[index], "notice")
    });
  }
  return nodes;
}

function onCommand(name, payload) {
  var command = readString(name, "");
  var input = payload && typeof payload === "object" ? payload : {};
  var counters = summarize(input);

  if (command === "cc-switch.inspect") {
    host.log("cc-switch inspect: providers=" + counters.totalProviders);
    return {
      pluginId: PLUGIN_ID,
      command: command,
      action: "reload",
      includeSecrets: false,
      counts: counters
    };
  }

  if (command === "cc-switch.export") {
    // Secrets are copied into a bundle only when the operator asked for them.
    var includeSecrets = input.includeSecrets === true;
    host.log("cc-switch export: includeSecrets=" + (includeSecrets ? "true" : "false"));
    return {
      pluginId: PLUGIN_ID,
      command: command,
      action: "export",
      includeSecrets: includeSecrets,
      counts: counters
    };
  }

  if (command === "cc-switch.policy") {
    return {
      pluginId: PLUGIN_ID,
      command: command,
      action: "policy",
      policies: POLICIES
    };
  }

  return {
    pluginId: PLUGIN_ID,
    command: command,
    action: "unknown",
    supportedCommands: SUPPORTED_COMMANDS
  };
}

function onRender(name, payload) {
  var surface = readString(name, "cc-switch-surface");
  var input = payload && typeof payload === "object" ? payload : {};
  var counters = summarize(input);

  var children = [
    {
      id: PLUGIN_ID + ".counts",
      type: "badge",
      text: "providers " + counters.totalProviders +
        " / importable " + counters.importableCount +
        " / subscription " + counters.oauthDirectAndAcpCount +
        " / acp only " + counters.acpOnlyCount
    }
  ];

  var providers = providerNodes(input);
  if (providers.length > 0) {
    children.push({
      id: PLUGIN_ID + ".providers",
      type: "list",
      children: providers
    });
  }

  var live = liveNodes(input);
  if (live.length > 0) {
    children.push({
      id: PLUGIN_ID + ".live-configs",
      type: "list",
      children: live
    });
  }

  var warnings = warningNodes(input);
  if (warnings.length > 0) {
    children.push({
      id: PLUGIN_ID + ".warnings",
      type: "list",
      children: warnings
    });
  }

  return {
    id: PLUGIN_ID + ".snapshot",
    type: "stack",
    props: { pluginId: PLUGIN_ID, surface: surface },
    children: children
  };
}
