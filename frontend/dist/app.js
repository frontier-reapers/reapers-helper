(() => {
  const el = (id) => document.getElementById(id);
  let latestState = null;
  let cachedCatalog = null;
  let activePreview = null;
  const panelManualState = new Map();
  let layoutRafId = 0;

  const UI_SCALE_KEY = "reapers-helper.uiScale";
  const UI_SCALE_MIN = 0.6;
  const UI_SCALE_MAX = 2.0;
  const UI_SCALE_STEP = 0.1;
  let currentUIScale = 1.0;

  function loadSavedUIScale() {
    try {
      const parsed = parseFloat(window.localStorage.getItem(UI_SCALE_KEY) || "1");
      if (Number.isFinite(parsed)) return parsed;
    } catch {}
    return 1.0;
  }

  function applyUIScale(next) {
    const clamped = Math.min(UI_SCALE_MAX, Math.max(UI_SCALE_MIN, Math.round(next * 10) / 10));
    currentUIScale = clamped;
    document.documentElement.style.zoom = clamped === 1 ? "" : String(clamped);
    try {
      if (clamped === 1) {
        window.localStorage.removeItem(UI_SCALE_KEY);
      } else {
        window.localStorage.setItem(UI_SCALE_KEY, String(clamped));
      }
    } catch {}
    schedulePanelLayout();
  }

  let transientAuthError = "";
  let transientSyncError = "";
  let transientTelemetryError = "";
  let currentNotices = [];
  let activeNoticeKey = "";
  let knownNoticeKeys = new Set();
  let loggedErrorNoticeKeys = new Set();
  const busyNoticeActions = new Set();
  let lastRenderedNoticeSig = "";
  let lastRenderedNoticeKey = "";
  let dismissedUpdateVersion = "";
  let dismissedLogoutAt = "";
  let latestLogsView = null;
  let logsViewMode = "raw";
  const UPDATE_CHECK_DEBOUNCE_MS = 5000;
  let updateCheckInFlight = false;
  let updateCheckCooldownUntil = 0;
  let updateCheckCooldownTimer = 0;
  let manualUpdateNotice = null;
  let manualUpdateNoticeTimer = 0;

  function api() {
    return window.go && window.go.main && window.go.main.App;
  }

  // Failures shown in the UI or thrown unhandled are also written to the log file.
  const recentClientErrors = new Map();
  function logClientError(message) {
    const text = String(message || "").trim();
    if (!text) return;
    const now = Date.now();
    const last = recentClientErrors.get(text);
    if (last && now - last < 30000) return;
    recentClientErrors.set(text, now);
    if (recentClientErrors.size > 50) recentClientErrors.delete(recentClientErrors.keys().next().value);
    try {
      const app = api();
      if (app && app.LogClientError) app.LogClientError(text).catch(() => {});
    } catch {}
  }
  window.addEventListener("error", (e) => {
    logClientError(`${e.message || "script error"} (${e.filename || "?"}:${e.lineno || 0})`);
  });
  window.addEventListener("unhandledrejection", (e) => {
    logClientError(`unhandled rejection: ${e.reason && e.reason.stack ? e.reason.stack : e.reason}`);
  });

  function setPanelCollapsed(section, collapsed) {
    if (!section) return;
    section.classList.toggle("is-collapsed", collapsed);
    const toggle = section.querySelector(".card-toggle");
    if (toggle) {
      toggle.setAttribute("aria-expanded", String(!collapsed));
    }
  }

  function layoutPanelsForViewport() {
    layoutRafId = 0;
    const panels = Array.from(document.querySelectorAll("section.card[data-panel]"));
    if (panels.length === 0) return;

    const activeEl = document.activeElement;
    const autoPanels = [];

    for (const section of panels) {
      const id = section.dataset.panel;
      const focusPinned =
        !!activeEl && section.contains(activeEl) && !activeEl.classList.contains("card-toggle");
      const manual = panelManualState.get(id);

      if (focusPinned || manual === "open") {
        setPanelCollapsed(section, false);
      } else if (manual === "closed") {
        setPanelCollapsed(section, true);
      } else {
        setPanelCollapsed(section, true);
        autoPanels.push(section);
      }
    }

    for (const section of autoPanels) {
      setPanelCollapsed(section, false);
      if (document.documentElement.scrollHeight > window.innerHeight + 2) {
        setPanelCollapsed(section, true);
      }
    }
  }

  function schedulePanelLayout() {
    if (layoutRafId) return;
    layoutRafId = window.requestAnimationFrame(layoutPanelsForViewport);
  }

  function truncateWallet(wallet) {
    if (!wallet || wallet.length <= 16) return wallet || "—";
    return wallet.slice(0, 8) + "…" + wallet.slice(-6);
  }

  function setAlert(node, text, kind) {
    if (!text) {
      node.hidden = true;
      node.textContent = "";
      node.className = "alert";
      schedulePanelLayout();
      return;
    }
    node.hidden = false;
    node.textContent = text;
    node.className = "alert alert-" + (kind || "info");
    if (kind === "error") logClientError(`${node.id || "alert"}: ${text}`);
    schedulePanelLayout();
  }

  function setDefaultSitrepTime() {
    const input = el("sitrep-time");
    if (!input.value) {
      const now = new Date();
      input.value = now.toISOString().slice(0, 16);
    }
  }

  function closePreviewModal() {
    if (activePreview) {
      try { activePreview.destroy(); } catch {}
      activePreview = null;
    }
    const modal = el("fit-preview-modal");
    if (modal) modal.hidden = true;
  }

  async function loadCatalog() {
    if (cachedCatalog) return cachedCatalog;
    const raw = await api().GetFittingCatalog();
    cachedCatalog = JSON.parse(raw);
    return cachedCatalog;
  }

  function formatInspectionSummary(insp) {
    const parts = [
      `${insp.mappedItems.length} modules`,
      `${insp.sectionCount} sections`,
    ];
    if (insp.portCount) parts.push(`${insp.portCount} port`);
    if (insp.linkCount) parts.push(`${insp.linkCount} links`);
    if (insp.shipShowInfo && Array.isArray(insp.shipShowInfo.attributes) && insp.shipShowInfo.attributes.length > 0) {
      parts.push(`${insp.shipShowInfo.attributes.length} attributes`);
    }
    if (insp.skippedModules && insp.skippedModules.length > 0) {
      parts.push(`${insp.skippedModules.length} skipped`);
    }
    return `${insp.assemblyName} (${parts.join(", ")})`;
  }

  function renderFitShowInfo(showInfo) {
    const details = el("fit-show-info");
    const summary = el("fit-show-info-summary");
    const meta = el("fit-show-info-meta");
    const tbody = el("fit-show-info-body");
    if (!details || !summary || !meta || !tbody) return;
    tbody.replaceChildren();
    if (!showInfo || !Array.isArray(showInfo.attributes)) {
      details.hidden = true;
      details.open = false;
      meta.textContent = "";
      return;
    }
    summary.textContent = `Ship Show Info (${showInfo.attributes.length} attributes)`;
    const idParts = [`Type #${showInfo.typeId}`];
    if (showInfo.itemId) idParts.push(`Item ${showInfo.itemId}`);
    meta.textContent = `${showInfo.title} · ${idParts.join(" · ")}`;
    for (const attr of showInfo.attributes) {
      const tr = document.createElement("tr");
      const nameTd = document.createElement("td");
      nameTd.textContent = attr.name || "";
      const valTd = document.createElement("td");
      valTd.className = "mono";
      valTd.textContent = attr.value || "";
      tr.appendChild(nameTd);
      tr.appendChild(valTd);
      tbody.appendChild(tr);
    }
    details.hidden = false;
  }

  function syncVersionButton(state) {
    const verEl = el("version-label");
    if (!verEl) return;
    const upd = (state && state.update) || {};
    verEl.textContent = (state && state.version) || (latestState && latestState.version) || "dev";
    const checking = updateCheckInFlight || upd.state === "checking";
    const inCooldown = Date.now() < updateCheckCooldownUntil;
    verEl.disabled = checking || inCooldown;
    verEl.classList.toggle("is-checking", checking);
    if (checking) {
      verEl.title = "Checking GitHub for updates…";
      verEl.setAttribute("aria-label", "Checking GitHub for updates");
    } else if (inCooldown) {
      verEl.title = "Recently checked — please wait a few seconds before checking again";
      verEl.setAttribute("aria-label", "Recently checked for updates; wait a few seconds before checking again");
    } else {
      verEl.title = "Click to check GitHub for updates";
      verEl.setAttribute("aria-label", "Check GitHub for updates");
    }
  }

  function render(state) {
    latestState = state;
    if (!state) return;

    syncVersionButton(state);
    const originLink = el("origin-label");
    if (state.origin) {
      originLink.textContent = state.origin;
      originLink.href = state.origin;
    }

    const upd = state.update || {};
    const badge = el("api-badge");
    if (state.authBusy) {
      badge.textContent = "Signing in…";
      badge.className = "badge badge-off";
    } else if (state.connected) {
      badge.textContent = "Connected";
      badge.className = "badge badge-ok";
    } else {
      badge.textContent = "Disconnected";
      badge.className = "badge badge-off";
    }

    el("btn-login").hidden = state.connected;
    el("btn-login").disabled = state.authBusy;
    el("btn-logout").hidden = !state.connected;
    el("btn-cancel-login").hidden = !state.authBusy;

    if (state.connected) {
      transientAuthError = "";
      dismissedLogoutAt = "";
    }

    const walletEl = el("wallet-value");
    const subCharEl = el("submission-char-value");
    if (state.connected && state.account) {
      walletEl.textContent = truncateWallet(state.account.wallet);
      walletEl.title = state.account.wallet || "";
      walletEl.classList.remove("muted");
      subCharEl.textContent = `${state.account.name} (${state.account.role})`;
      subCharEl.classList.remove("muted");
    } else {
      walletEl.textContent = "Not signed in";
      walletEl.title = "";
      walletEl.classList.add("muted");
      subCharEl.textContent = "—";
      subCharEl.classList.add("muted");
    }

    const sync = state.sync || {};
    const circuitOpen = !!sync.circuitOpen;
    if (sync.lastError) transientSyncError = "";
    const clientEl = el("client-status-value");
    if (sync.clientRunning) {
      clientEl.textContent = sync.cliExists
        ? `Running (${sync.server || "stillness"})`
        : "Running (GhostProtocol CLI not found)";
      clientEl.classList.remove("muted");
    } else {
      clientEl.textContent = "Idle (exefile.exe not detected)";
      clientEl.classList.add("muted");
    }

    const cliPathEl = el("cli-path-value");
    if (cliPathEl) {
      if (sync.cliExists && sync.cliPath) {
        cliPathEl.textContent = sync.cliPath;
        cliPathEl.title = state.cliEnvOverride
          ? `${sync.cliPath} (overridden by GHOSTPROTOCOL_CLI)`
          : sync.cliPath;
        cliPathEl.classList.remove("muted", "cli-missing");
      } else {
        cliPathEl.textContent = sync.cliPath
          ? `Not found (${sync.cliPath})`
          : "Not found (click Browse…)";
        cliPathEl.title = sync.cliPath || "";
        cliPathEl.classList.remove("muted");
        cliPathEl.classList.add("cli-missing");
      }
    }
    const btnChooseCli = el("btn-choose-cli");
    if (btnChooseCli) {
      btnChooseCli.disabled = !!state.cliEnvOverride;
      btnChooseCli.title = state.cliEnvOverride
        ? "Overridden by GHOSTPROTOCOL_CLI environment variable"
        : "Select the GhostProtocol executable";
    }
    const btnResetCli = el("btn-reset-cli");
    if (btnResetCli) {
      btnResetCli.hidden = !(sync.cliExplicit && !state.cliEnvOverride);
    }

    const sel = el("game-char-select");
    const clients = sync.gameClients || [];
    sel.innerHTML = "";
    if (clients.length === 0) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = sync.clientRunning ? "No paired clients" : "Client not open";
      sel.appendChild(opt);
      sel.title = sync.clientRunning
        ? "In-game go to Settings → Ghost Protocol and check 'Allow external programs'"
        : opt.textContent;
      sel.disabled = true;
    } else {
      clients.forEach((c) => {
        const opt = document.createElement("option");
        opt.value = c.characterName;
        opt.textContent = `${c.characterName} (${c.paired ? "paired" : "unpaired"})`;
        if (c.characterName === sync.selectedCharacter) opt.selected = true;
        sel.appendChild(opt);
      });
      sel.title = "";
      sel.disabled = false;
    }

    const btnPair = el("btn-pair");
    btnPair.hidden = !(sync.clientRunning && sync.selectedCharacter && !sync.selectedPaired);
    btnPair.disabled = circuitOpen;

    el("sync-message").textContent = sync.syncing
      ? (sync.lastSyncMessage || "Syncing with Reapers Arsenal…")
      : (sync.lastSyncMessage || "Idle");
    renderUnmappedKills(sync.unmappedKills || []);

    const btnRearm = el("btn-rearm");
    if (btnRearm) btnRearm.hidden = !circuitOpen;
    el("btn-pause").textContent = sync.paused ? "Resume Sync" : "Pause Sync";
    const btnSyncNow = el("btn-sync-now");
    btnSyncNow.disabled = !!(sync.syncing || circuitOpen);
    btnSyncNow.title = circuitOpen ? "Circuit breaker open — click Re-arm to retry" : "";
    const syncScopeHint = el("sync-scope-hint");
    if (syncScopeHint) {
      syncScopeHint.textContent =
        "Pause Sync stops background gameplay uploads (survives restart). Manual Fit/SITREP actions and Telemetry Status are controlled separately. " +
        (state.minimizeToTray
          ? "Closing the window minimizes to tray — use Quit to exit."
          : "Closing the window exits Reapers Helper.");
    }

    const worldEl = el("world-value");
    const worldLabel = sync.activeWorldName || sync.activeWorldId;
    worldEl.textContent = worldLabel
      ? `${worldLabel} (v${sync.activeWorldVersion})`
      : "—";
    worldEl.title = sync.activeWorldId || "";
    el("system-value").textContent = sync.currentSystemName
      ? `${sync.currentSystemName} (${sync.currentSystemId})`
      : "—";
    el("last-sync-value").textContent = sync.lastSyncAt || "—";

    el("cnt-systems").textContent = String(sync.systemsSynced || 0);
    el("cnt-surveys").textContent = String(sync.surveysSynced || 0);
    el("cnt-gates").textContent = String(sync.connectionsSynced || 0);
    el("cnt-kills").textContent = String(sync.killmailsSynced || 0);
    el("cnt-mining").textContent = String(sync.miningSynced || 0);

    el("sitrep-system-pill").textContent = sync.currentSystemName
      ? `System: ${sync.currentSystemName}`
      : "System: none";

    const proxHeading = el("proximity-heading-text");
    if (proxHeading) {
      proxHeading.textContent = sync.currentSystemName
        ? `Proximity (${sync.currentSystemName})`
        : "Proximity";
    }

    const canSubmit = state.connected;
    const fitReady = sync.clientRunning && sync.selectedPaired && !circuitOpen;
    el("btn-submit-sitrep").disabled = !canSubmit;
    el("btn-submit-fit").disabled = !(canSubmit && fitReady);
    el("btn-inspect-fit").disabled = !fitReady;
    el("btn-preview-fit").disabled = !fitReady;
    maybeRefreshSitrepOnChange(sync);
    renderTelemetry(state.telemetry || null, state.connected, state.authBusy);
    renderNotices(state);
    armSitrepTimer((state.settings && state.settings.sitrepRefreshSeconds) || 60);
    schedulePanelLayout();
  }

  function formatRelativeAge(ms) {
    if (!ms) return "";
    const diffSec = Math.max(0, Math.floor((Date.now() - ms) / 1000));
    if (diffSec < 60) return `${diffSec}s ago`;
    const diffMin = Math.floor(diffSec / 60);
    if (diffMin < 60) return `${diffMin}m ago`;
    return `${Math.floor(diffMin / 60)}h ago`;
  }

  function formatGridDistance(meters) {
    if (!meters || meters <= 0) return "";
    return meters >= 1000 ? `${(meters / 1000).toFixed(1)} km` : `${Math.round(meters)} m`;
  }

  function renderTelemetry(tel, connected, authBusy) {
    const upgradeModal = el("telemetry-upgrade-modal");
    const badge = el("telemetry-status-badge");
    const headerBadge = el("header-telemetry-badge");
    const btnPause = el("btn-pause-status");
    const durSel = el("telemetry-pause-duration");
    const btnEnable = el("btn-enable-telemetry");
    const btnRearm = el("btn-rearm-telemetry");
    if (!tel) {
      if (upgradeModal) upgradeModal.hidden = true;
      if (headerBadge) {
        headerBadge.textContent = "Offline";
        headerBadge.className = "badge badge-off";
        headerBadge.title = "";
      }
      return;
    }

    // While a browser OAuth upgrade is in flight, keep the modal closed and block re-entry.
    if (upgradeModal) upgradeModal.hidden = !(connected && tel.showUpgradeModal && !authBusy);
    if (btnEnable) btnEnable.disabled = !!authBusy;
    el("btn-telemetry-upgrade-accept").disabled = !!authBusy;

    const labels = {
      online: ["Online", "badge badge-ok"],
      offline: ["Offline", "badge badge-off"],
      paused: ["Paused", "badge badge-paused"],
      ineligible: ["Not eligible", "badge badge-off"],
      opt_in_required: ["Opt-in required", "badge badge-warn"],
    };
    const [label, cls] = labels[tel.state] || labels.offline;
    const badgeText = tel.state === "paused" && tel.pausedUntil ? `Paused until ${tel.pausedUntil.slice(11, 16)}Z` : label;
    const badgeTitle = tel.state === "paused" && tel.pausedUntil ? badgeText : "";
    if (badge) {
      badge.textContent = badgeText;
      badge.className = cls;
      badge.title = badgeTitle;
    }
    if (headerBadge) {
      headerBadge.textContent = badgeText;
      headerBadge.className = cls;
      headerBadge.title = badgeTitle;
    }
    const optedIn = !!(connected && tel.eligible && tel.hasScopes && tel.consented);
    if (btnPause) {
      btnPause.hidden = !optedIn;
      btnPause.textContent = tel.paused ? "Resume Status" : "Pause Status";
    }
    if (durSel) durSel.hidden = !optedIn || tel.paused;
    if (btnEnable) btnEnable.hidden = !(connected && tel.eligible && (!tel.hasScopes || !tel.consented));
    if (btnRearm) btnRearm.hidden = !tel.circuitOpen;

    const listEl = el("proximity-list");
    const emptyEl = el("proximity-empty");
    const pillEl = el("proximity-count-pill");
    const nearby = tel.proximity || [];
    if (pillEl) pillEl.textContent = `${nearby.length} nearby`;
    if (listEl && emptyEl) {
      listEl.innerHTML = "";
      if (!nearby.length) {
        listEl.hidden = true;
        emptyEl.hidden = false;
        emptyEl.textContent = tel.paused
          ? "Status reporting is paused — proximity is disabled."
          : (tel.state === "online" ? "No other opted-in tribe members in this system." : "Go online with telemetry enabled to see same-system tribe members.");
      } else {
        emptyEl.hidden = true;
        listEl.hidden = false;
        nearby.forEach((pilot) => {
          const li = document.createElement("li");
          li.className = "proximity-item" + (pilot.visibleOnGrid ? " is-on-grid" : "");
          const name = document.createElement("strong");
          name.textContent = pilot.characterName;
          li.appendChild(name);
          if (pilot.visibleOnGrid) {
            const tag = document.createElement("span");
            tag.className = "badge badge-ok";
            const dist = formatGridDistance(pilot.distanceM);
            tag.textContent = dist ? `On grid · ${dist}` : "On grid";
            li.appendChild(tag);
          }
          const meta = document.createElement("span");
          meta.className = "mono muted small";
          const age = formatRelativeAge(pilot.lastSeenAt);
          meta.textContent = age ? `0 ly · ${age}` : "0 ly";
          li.appendChild(meta);
          listEl.appendChild(li);
        });
      }
    }
  }

  async function handleRearmSync(btn) {
    if (btn) btn.disabled = true;
    try {
      const st = await api().RearmSync();
      transientSyncError = "";
      render(st);
    } catch (err) {
      transientSyncError = "Failed to re-arm sync: " + err;
      renderNotices(latestState);
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function handleManualUpdateCheck() {
    if (updateCheckInFlight || Date.now() < updateCheckCooldownUntil) return;
    if (!api() || !api().CheckForUpdate) return;
    updateCheckInFlight = true;
    updateCheckCooldownUntil = Date.now() + UPDATE_CHECK_DEBOUNCE_MS;
    dismissedUpdateVersion = "";
    manualUpdateNotice = null;
    if (manualUpdateNoticeTimer) {
      clearTimeout(manualUpdateNoticeTimer);
      manualUpdateNoticeTimer = 0;
    }
    if (updateCheckCooldownTimer) {
      clearTimeout(updateCheckCooldownTimer);
    }
    updateCheckCooldownTimer = setTimeout(() => {
      updateCheckCooldownTimer = 0;
      syncVersionButton(latestState);
    }, UPDATE_CHECK_DEBOUNCE_MS);
    syncVersionButton(latestState);
    try {
      const st = await api().CheckForUpdate();
      const upd = (st && st.update) || {};
      if (upd.state === "up_to_date") {
        manualUpdateNotice = {
          kind: "ok",
          title: "Reapers Helper is up to date",
          detail: upd.latestVersion
            ? `Current version ${st.version || upd.currentVersion} (latest GitHub release: ${upd.latestVersion})`
            : "",
        };
        manualUpdateNoticeTimer = setTimeout(() => {
          manualUpdateNoticeTimer = 0;
          manualUpdateNotice = null;
          renderNotices(latestState);
        }, 6000);
      } else if (upd.state === "disabled") {
        manualUpdateNotice = {
          kind: "info",
          title: upd.message || "Update checks disabled for this build",
          detail: "",
          releaseUrl: upd.releaseUrl || "",
        };
      } else {
        manualUpdateNotice = null;
      }
      render(st);
    } catch (err) {
      logClientError("Manual update check failed: " + err);
      manualUpdateNotice = {
        kind: "warn",
        title: "Update check failed",
        detail: String(err),
      };
      renderNotices(latestState);
    } finally {
      updateCheckInFlight = false;
      syncVersionButton(latestState);
    }
  }

  async function handleApplyUpdate(btn) {
    if (btn) btn.disabled = true;
    try {
      const st = await api().ApplyUpdate();
      dismissedUpdateVersion = "";
      render(st);
    } catch (err) {
      logClientError("Update failed: " + err);
      try {
        render(await api().GetState());
      } catch (_) {}
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function handleOpenUpdateRelease(btn) {
    if (btn) btn.disabled = true;
    try {
      await api().OpenUpdateRelease();
    } catch (err) {
      logClientError("Failed to open release page: " + err);
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function handleOpenUpdateStore(btn) {
    if (btn) btn.disabled = true;
    try {
      await api().OpenUpdateStore();
    } catch (err) {
      logClientError("Failed to open Microsoft Store: " + err);
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function handleRearmTelemetry(btn) {
    if (btn) btn.disabled = true;
    try {
      const st = await api().RearmTelemetry();
      transientTelemetryError = "";
      render(st);
    } catch (err) {
      transientTelemetryError = "Failed to re-arm telemetry: " + err;
      renderNotices(latestState);
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function handleRearmErrorReporting(btn) {
    if (btn) btn.disabled = true;
    try {
      const st = await api().RearmErrorReporting();
      transientTelemetryError = "";
      render(st);
    } catch (err) {
      transientTelemetryError = "Failed to re-arm error reporting: " + err;
      renderNotices(latestState);
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  function formatPendingErrorWirePayload(item) {
    const payload = {
      category: item.category || "other",
      errorCode: item.errorCode || "unknown_error",
      summary: item.summary || "",
    };
    if (item.detail && Object.keys(item.detail).length > 0) {
      payload.detail = item.detail;
    }
    payload.helperVersion = item.helperVersion || "dev";
    payload.platform = item.platform || "";
    return JSON.stringify(payload, null, 2);
  }

  function buildNotices(state) {
    if (!state) return [];
    const notices = [];
    const sync = state.sync || {};
    const tel = state.telemetry || {};
    const upd = state.update || {};
    const clients = sync.gameClients || [];

    if (sync.circuitOpen) {
      const countLabel = `${sync.consecutiveFailures || 0}/${sync.maxFailures || 5} consecutive failures`;
      const errDetail = sync.circuitError || sync.lastError || "";
      notices.push({
        key: "circuit-sync",
        priority: 100,
        kind: "error",
        title: "GhostProtocol / Sync Paused (Circuit Breaker Open)",
        detail: errDetail ? `${countLabel}: ${errDetail}` : countLabel,
        actions: [{ label: "Re-arm", primary: true, onClick: (btn) => handleRearmSync(btn) }],
      });
    }
    if (tel.circuitOpen) {
      notices.push({
        key: "circuit-telemetry",
        priority: 100,
        kind: "error",
        title: "Telemetry Paused (Circuit Breaker Open)",
        detail: tel.circuitError || "",
        actions: [{ label: "Re-arm Telemetry", primary: true, onClick: (btn) => handleRearmTelemetry(btn) }],
      });
    }
    if (tel.errorCircuitOpen) {
      notices.push({
        key: "circuit-error-reporting",
        priority: 100,
        kind: "error",
        title: "Error Reporting Paused (Circuit Breaker Open)",
        detail: tel.errorCircuitError || "",
        actions: [{ label: "Re-arm", primary: true, onClick: (btn) => handleRearmErrorReporting(btn) }],
      });
    }

    const authErr = state.authError || transientAuthError;
    if (authErr) {
      const actions = !state.authError && transientAuthError
        ? [{ label: "Dismiss", onClick: () => { transientAuthError = ""; renderNotices(latestState); } }]
        : [];
      notices.push({
        key: "error-auth",
        priority: 90,
        kind: "error",
        title: "Authentication Error",
        detail: authErr,
        actions,
      });
    }

    const lo = state.lastLogout;
    if (!state.connected && lo && lo.at && lo.at !== dismissedLogoutAt) {
      const parts = [];
      parts.push(lo.localSignedOut ? "Local session cleared." : "Local session clear pending.");
      parts.push(
        lo.keychainCleared
          ? "OS keychain token removed."
          : `OS keychain removal FAILED (${lo.keychainError || "unknown error"}).`
      );
      if (!lo.remoteAttempted) {
        parts.push("Server revocation skipped (no stored refresh token).");
      } else if (lo.remoteRevoked) {
        parts.push("Server OAuth grant revoked.");
      } else {
        parts.push(`Server revocation FAILED (${lo.remoteError || "unknown error"}) — revoke in Arsenal Connected Apps.`);
      }
      parts.push("Past submissions, any stored presence row, and local logs/preferences were not removed.");

      let kind = "info";
      let title = "Signed out";
      if (!lo.keychainCleared) {
        kind = "error";
        title = "Signed out locally — OS keychain removal failed";
      } else if (lo.remoteAttempted && !lo.remoteRevoked) {
        kind = "warn";
        title = "Signed out locally — server revocation failed";
      }

      const actions = [];
      if (lo.remoteAttempted && !lo.remoteRevoked) {
        actions.push({
          label: "Manage Connected Apps",
          primary: true,
          onClick: async () => {
            try {
              await api().OpenAccountConnections();
            } catch (err) {
              logClientError(`open account connections failed: ${err}`);
            }
          },
        });
      }
      actions.push({ label: "Data & Privacy", onClick: () => openPrivacyModal() });
      actions.push({
        label: "Dismiss",
        onClick: () => {
          dismissedLogoutAt = lo.at;
          renderNotices(latestState);
        },
      });
      notices.push({
        key: `logout-outcome:${lo.at}`,
        priority: kind === "error" ? 95 : (kind === "warn" ? 85 : 55),
        kind,
        title,
        detail: parts.join(" "),
        actions,
      });
    }

    const syncErr = sync.lastError || transientSyncError;
    if (syncErr && !sync.circuitOpen) {
      const actions = !sync.lastError && transientSyncError
        ? [{ label: "Dismiss", onClick: () => { transientSyncError = ""; renderNotices(latestState); } }]
        : [];
      notices.push({
        key: "error-sync",
        priority: 90,
        kind: "error",
        title: "Sync Error",
        detail: syncErr,
        actions,
      });
    }

    const telErr = (!tel.circuitOpen && tel.lastError) || transientTelemetryError;
    if (telErr) {
      const actions = !tel.lastError && transientTelemetryError
        ? [{ label: "Dismiss", onClick: () => { transientTelemetryError = ""; renderNotices(latestState); } }]
        : [];
      notices.push({
        key: "error-telemetry",
        priority: 90,
        kind: "error",
        title: "Telemetry Error",
        detail: telErr,
        actions,
      });
    }

    const pendingErrors = tel.pendingErrors || [];
    if (pendingErrors.length > 1) {
      const previewList = pendingErrors.map((item) => JSON.parse(formatPendingErrorWirePayload(item)));
      notices.push({
        key: "pending-errors-all",
        priority: 76,
        kind: "warn",
        title: `Error Reporting: ${pendingErrors.length} failures can be sent to Reapers Arsenal for triage`,
        detail: pendingErrors
          .slice(0, 3)
          .map((p) => `[${p.subjectLabel || "data"}] ${p.summary || p.errorCode}`)
          .join(" · "),
        expandSummary: `What will be sent (${pendingErrors.length} reports)`,
        expandText: JSON.stringify(previewList, null, 2),
        actions: [
          {
            label: "Send all",
            primary: true,
            onClick: async () => {
              try {
                const st = await api().SendAllPendingErrorReports();
                render(st);
              } catch (err) {
                transientTelemetryError = "Failed to send error reports: " + err;
                renderNotices(latestState);
              }
            },
          },
          {
            label: "Ignore all",
            onClick: async () => {
              const st = await api().IgnoreAllPendingErrorReports();
              render(st);
            },
          },
        ],
      });
    }
    for (const item of pendingErrors) {
      const subject = item.subjectLabel || "data";
      const prefix = item.count > 1 ? `(${item.count}x) ` : "";
      notices.push({
        key: `pending-error:${item.id}`,
        priority: 75,
        kind: "warn",
        title: `Error Reporting: Failed to add ${subject} due to an error - Helper can send these failures to Reapers Arsenal for triage`,
        detail: item.summary ? `${prefix}${item.summary}` : "",
        expandSummary: "What will be sent",
        expandText: formatPendingErrorWirePayload(item),
        actions: [
          {
            label: "Send",
            primary: true,
            onClick: async () => {
              try {
                const st = await api().SendPendingErrorReport(item.id);
                render(st);
              } catch (err) {
                transientTelemetryError = "Failed to send error report: " + err;
                renderNotices(latestState);
              }
            },
          },
          {
            label: "Ignore",
            onClick: async () => {
              const st = await api().IgnorePendingErrorReport(item.id);
              render(st);
            },
          },
        ],
      });
    }

    if (tel.showWarning) {
      notices.push({
        key: "telemetry-warning",
        priority: 65,
        kind: "telemetry-warn",
        title: "Reapers Arsenal is receiving your live In-Game Location (EVE Frontier solar system — never GPS) for same-system proximity warnings.",
        detail: "Click Pause Status below to pause live sharing (timed or indefinite; survives restart). Pausing hides live status without withdrawing consent or erasing records — open Data & Privacy to revoke grants, withdraw consent, or request deletion.",
        actions: [
          {
            label: "Data & Privacy",
            onClick: () => openPrivacyModal(),
          },
          {
            label: "Dismiss",
            onClick: async () => render(await api().DismissTelemetryWarning()),
          },
        ],
      });
    }

    if (state.characterMismatch) {
      notices.push({
        key: "character-mismatch",
        priority: 60,
        kind: "warn",
        title: "Character Mismatch",
        detail: "Local EVE Frontier character differs from your Reapers Arsenal submission character. Submissions will be attributed to your connected Reapers Arsenal character.",
        actions: [],
      });
    }

    if (sync.miningNote) {
      notices.push({
        key: "mining-note",
        priority: 60,
        kind: "warn",
        title: "Mining Sync",
        detail: sync.miningNote,
        actions: [],
      });
    }

    if (upd.state === "available") {
      const ver = upd.latestVersion || "new release";
      if (dismissedUpdateVersion !== ver) {
        if (upd.storeManaged) {
          notices.push({
            key: "update-available",
            priority: 70,
            kind: "info",
            title: "A new version of Reapers Helper is available from the Microsoft Store.",
            detail: upd.latestVersion ? `Version ${upd.latestVersion} is ready to install via the Microsoft Store.` : "",
            actions: [
              { label: "Update Now", primary: true, onClick: (btn) => handleOpenUpdateStore(btn) },
              {
                label: "Later",
                onClick: () => {
                  dismissedUpdateVersion = ver;
                  renderNotices(latestState);
                },
              },
            ],
          });
        } else {
          const actions = [
            { label: "Accept & Update", primary: true, onClick: (btn) => handleApplyUpdate(btn) },
          ];
          if (upd.releaseUrl) {
            actions.push({ label: "Release Notes", onClick: (btn) => handleOpenUpdateRelease(btn) });
          }
          actions.push({
            label: "Later",
            onClick: () => {
              dismissedUpdateVersion = ver;
              renderNotices(latestState);
            },
          });
          notices.push({
            key: "update-available",
            priority: 70,
            kind: "info",
            title: `Update available: ${ver}`,
            detail: "Click Accept & Update to download, verify SHA-256, and restart Reapers Helper.",
            actions,
          });
        }
      }
    }

    if (upd.state === "error") {
      const actions = [];
      if (upd.latestVersion) {
        actions.push({ label: "Retry Update", primary: true, onClick: (btn) => handleApplyUpdate(btn) });
      }
      if (upd.releaseUrl) {
        actions.push({ label: "Download Manually", onClick: (btn) => handleOpenUpdateRelease(btn) });
      }
      notices.push({
        key: "update-error",
        priority: 60,
        kind: "warn",
        title: upd.error ? `Update error: ${upd.error}` : (upd.message || "Update failed."),
        detail: "",
        actions,
      });
    }

    if (sync.clientRunning && sync.cliExists && clients.length === 0) {
      notices.push({
        key: "ghost-enable-help",
        priority: 40,
        kind: "info",
        title: "No characters were available via Ghost Protocol.",
        detail: "In-game go to Settings → Ghost Protocol and check 'Allow external programs'.",
        actions: [],
      });
    }

    if (sync.killmailNote) {
      notices.push({
        key: "killmail-note",
        priority: 40,
        kind: "info",
        title: "Killmail Sync",
        detail: sync.killmailNote,
        actions: [],
      });
    }

    if (upd.state === "downloading" || upd.state === "applying" || upd.state === "restarting") {
      notices.push({
        key: "update-progress",
        priority: 40,
        kind: "info",
        title: upd.message || "Updating Reapers Helper…",
        detail: "",
        actions: [],
      });
    } else if (upd.state === "updated") {
      notices.push({
        key: "update-installed",
        priority: 40,
        kind: "ok",
        title: upd.message || "Update installed — please restart Reapers Helper.",
        detail: "",
        actions: [],
      });
    }

    if (
      manualUpdateNotice &&
      upd.state !== "available" &&
      upd.state !== "error" &&
      upd.state !== "downloading" &&
      upd.state !== "applying" &&
      upd.state !== "restarting" &&
      upd.state !== "updated"
    ) {
      const actions = [];
      if (manualUpdateNotice.releaseUrl) {
        actions.push({
          label: "Release Notes",
          onClick: (btn) => handleOpenUpdateRelease(btn),
        });
      }
      actions.push({
        label: "Dismiss",
        onClick: () => {
          manualUpdateNotice = null;
          if (manualUpdateNoticeTimer) {
            clearTimeout(manualUpdateNoticeTimer);
            manualUpdateNoticeTimer = 0;
          }
          renderNotices(latestState);
        },
      });
      notices.push({
        key: "manual-update-result",
        priority: 45,
        kind: manualUpdateNotice.kind || "info",
        title: manualUpdateNotice.title || "",
        detail: manualUpdateNotice.detail || "",
        actions,
      });
    }

    notices.sort((a, b) => b.priority - a.priority);
    return notices;
  }

  function renderActiveNotice() {
    const stack = el("notice-stack");
    const banner = el("notice-banner");
    const nav = el("notice-nav");
    const counter = el("notice-counter");
    const titleEl = el("notice-title");
    const detailEl = el("notice-detail");
    const expandEl = el("notice-expand");
    const expandSummaryEl = el("notice-expand-summary");
    const expandPreEl = el("notice-expand-pre");
    const actionsEl = el("notice-actions");
    if (!stack || !banner) return;

    if (!currentNotices.length) {
      stack.hidden = true;
      actionsEl.textContent = "";
      lastRenderedNoticeSig = "";
      lastRenderedNoticeKey = "";
      if (expandEl) {
        expandEl.hidden = true;
        expandEl.open = false;
      }
      schedulePanelLayout();
      return;
    }

    let idx = currentNotices.findIndex((n) => n.key === activeNoticeKey);
    if (idx < 0) {
      idx = 0;
      activeNoticeKey = currentNotices[0].key;
    }
    const notice = currentNotices[idx];
    stack.hidden = false;

    if (currentNotices.length > 1) {
      nav.hidden = false;
      counter.textContent = `${idx + 1}/${currentNotices.length}`;
    } else {
      nav.hidden = true;
    }

    const acts = notice.actions || [];
    const sig = [
      notice.key,
      notice.kind || "info",
      notice.title || "",
      notice.detail || "",
      notice.expandSummary || "",
      notice.expandText || "",
      acts.map((a) => `${a.label}:${!!a.primary}:${busyNoticeActions.has(`${notice.key}:${a.label}`)}`).join(","),
    ].join("\u0000");

    if (sig === lastRenderedNoticeSig) {
      return;
    }
    const sameNoticeKey = notice.key === lastRenderedNoticeKey;
    const prevExpandOpen = !!(sameNoticeKey && expandEl && expandEl.open);
    lastRenderedNoticeSig = sig;
    lastRenderedNoticeKey = notice.key;

    banner.className = `alert notice-banner alert-${notice.kind || "info"}`;
    banner.setAttribute("role", notice.kind === "error" ? "alert" : "status");

    titleEl.textContent = notice.title || "";
    if (notice.detail) {
      detailEl.hidden = false;
      detailEl.textContent = notice.detail;
    } else {
      detailEl.hidden = true;
      detailEl.textContent = "";
    }

    if (expandEl && expandSummaryEl && expandPreEl) {
      if (notice.expandText) {
        expandEl.hidden = false;
        expandEl.open = prevExpandOpen;
        expandSummaryEl.textContent = notice.expandSummary || "What will be sent";
        expandPreEl.textContent = notice.expandText;
      } else {
        expandEl.hidden = true;
        expandEl.open = false;
        expandPreEl.textContent = "";
      }
    }

    actionsEl.textContent = "";
    if (acts.length > 0) {
      actionsEl.hidden = false;
      for (const act of acts) {
        const actionId = `${notice.key}:${act.label}`;
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = act.primary ? "btn btn-primary btn-sm" : "btn btn-secondary btn-sm";
        btn.textContent = act.label;
        btn.disabled = busyNoticeActions.has(actionId);
        btn.addEventListener("click", async () => {
          if (busyNoticeActions.has(actionId)) return;
          busyNoticeActions.add(actionId);
          btn.disabled = true;
          try {
            await act.onClick(btn);
          } finally {
            busyNoticeActions.delete(actionId);
            btn.disabled = false;
            lastRenderedNoticeSig = "";
            renderActiveNotice();
          }
        });
        actionsEl.appendChild(btn);
      }
    } else {
      actionsEl.hidden = true;
    }
    schedulePanelLayout();
  }

  function renderNotices(state) {
    const notices = buildNotices(state);
    const prevIdx = notices.findIndex((n) => n.key === activeNoticeKey);
    const currentPriority = prevIdx >= 0 ? notices[prevIdx].priority : -1;
    const hasNewHigherPriority = notices.some(
      (n) => !knownNoticeKeys.has(n.key) && n.priority > currentPriority
    );

    const nextErrorKeys = new Set();
    for (const n of notices) {
      if (n.kind === "error") {
        nextErrorKeys.add(n.key);
        if (!loggedErrorNoticeKeys.has(n.key)) {
          logClientError(`${n.key}: ${n.detail || n.title}`);
        }
      }
    }
    loggedErrorNoticeKeys = nextErrorKeys;

    currentNotices = notices;
    if (!notices.length) {
      activeNoticeKey = "";
    } else if (hasNewHigherPriority || prevIdx < 0) {
      activeNoticeKey = notices[0].key;
    }
    knownNoticeKeys = new Set(notices.map((n) => n.key));
    renderActiveNotice();
  }

  function stepNotice(delta) {
    if (currentNotices.length <= 1) return;
    let idx = currentNotices.findIndex((n) => n.key === activeNoticeKey);
    if (idx < 0) idx = 0;
    const next = (idx + delta + currentNotices.length) % currentNotices.length;
    activeNoticeKey = currentNotices[next].key;
    renderActiveNotice();
  }

  let sitrepTimer = 0;
  let sitrepTimerSeconds = 0;
  function armSitrepTimer(seconds) {
    if (seconds === sitrepTimerSeconds) return;
    sitrepTimerSeconds = seconds;
    if (sitrepTimer) clearInterval(sitrepTimer);
    sitrepTimer = setInterval(refreshSitrepSuggestion, seconds * 1000);
  }

  function fillSettingsForm(settings) {
    el("set-sitrep-seconds").value = settings.sitrepRefreshSeconds;
    el("set-sync-seconds").value = settings.syncIntervalSeconds;
    el("set-minimize-tray").checked = !!settings.minimizeToTray;
  }

  function readSettingsForm() {
    return {
      sitrepRefreshSeconds: parseInt(el("set-sitrep-seconds").value, 10) || 0,
      syncIntervalSeconds: parseInt(el("set-sync-seconds").value, 10) || 0,
      minimizeToTray: el("set-minimize-tray").checked,
    };
  }

  async function openSettings() {
    setAlert(el("settings-feedback"), "", "info");
    try {
      const view = await api().GetSettings();
      el("settings-path").textContent = view.path || "";
      fillSettingsForm(view.settings);
      el("settings-modal").hidden = false;
    } catch (err) {
      logClientError(`open settings failed: ${err}`);
    }
  }

  function closeSettings() {
    el("settings-modal").hidden = true;
  }

  function initInfoToggletips() {
    const triggers = Array.from(document.querySelectorAll("[interestfor]"));
    if (!triggers.length) return;

    // Where popover="hint" is unsupported (e.g. WebKitGTK/Safari), switch toggletips
    // to popover="auto" on beforetoggle so light-dismiss and Escape work cleanly.
    const probe = document.createElement("div");
    if ("popover" in probe) {
      probe.popover = "hint";
      if (probe.popover !== "hint") {
        document.addEventListener(
          "beforetoggle",
          (e) => {
            const target = e.target;
            if (
              e.newState === "open" &&
              target &&
              target.getAttribute &&
              target.getAttribute("popover") === "hint" &&
              target.id &&
              document.querySelector(`[popovertarget="${CSS.escape(target.id)}"]`)
            ) {
              target.popover = "auto";
            }
          },
          true
        );
      }
    }

    // Keep aria-expanded synced with the popover's actual open/closed state.
    document.addEventListener(
      "toggle",
      (e) => {
        const target = e.target;
        if (!target || !target.id) return;
        const expanded = e.newState === "open";
        document.querySelectorAll(`[interestfor="${CSS.escape(target.id)}"]`).forEach((btn) => {
          btn.setAttribute("aria-expanded", String(expanded));
        });
      },
      true
    );

    // Hover/focus fallback where native interest invokers are not yet available.
    if (!("interestForElement" in HTMLButtonElement.prototype)) {
      triggers.forEach((btn) => {
        const target = el(btn.getAttribute("interestfor"));
        if (!target || typeof target.showPopover !== "function") return;
        let hideTimer = 0;
        const cancelHide = () => {
          if (hideTimer) {
            clearTimeout(hideTimer);
            hideTimer = 0;
          }
        };
        const show = () => {
          cancelHide();
          try {
            if (!target.matches(":popover-open")) {
              try {
                target.showPopover({ source: btn });
              } catch {
                target.showPopover();
              }
            }
          } catch {}
        };
        const scheduleHide = () => {
          cancelHide();
          hideTimer = setTimeout(() => {
            hideTimer = 0;
            try {
              if (target.matches(":popover-open")) target.hidePopover();
            } catch {}
          }, 180);
        };
        btn.addEventListener("mouseenter", show);
        btn.addEventListener("mouseleave", scheduleHide);
        btn.addEventListener("focus", show);
        btn.addEventListener("blur", scheduleHide);
        target.addEventListener("mouseenter", cancelHide);
        target.addEventListener("mouseleave", scheduleHide);
        target.addEventListener("focusin", cancelHide);
        target.addEventListener("focusout", (e) => {
          if (!target.contains(e.relatedTarget) && e.relatedTarget !== btn) {
            scheduleHide();
          }
        });
      });
    }
  }

  function closePopoverMenu(menuId) {
    const menu = el(menuId);
    if (!menu) return;
    try {
      if (menu.matches(":popover-open") && typeof menu.hidePopover === "function") {
        menu.hidePopover();
      }
    } catch {}
  }

  function initPopupMenu(triggerId, menuId) {
    const trigger = el(triggerId);
    const menu = el(menuId);
    if (!trigger || !menu) return;
    const list = menu.querySelector('[focusgroup~="menu"]');
    const items = () =>
      list
        ? Array.from(list.querySelectorAll("button.app-menu-item")).filter((b) => !b.disabled)
        : [];

    let openedByPointer = false;
    let enterFirstOnOpen = false;

    const toggleMenu = () => {
      try {
        try {
          menu.togglePopover({ source: trigger });
        } catch {
          menu.togglePopover();
        }
      } catch {}
    };

    trigger.addEventListener("pointerdown", () => {
      openedByPointer = true;
    });

    if (!("commandForElement" in HTMLButtonElement.prototype)) {
      trigger.addEventListener("click", () => {
        if (!openedByPointer) enterFirstOnOpen = true;
        toggleMenu();
      });
    } else {
      trigger.addEventListener("click", () => {
        if (!openedByPointer) enterFirstOnOpen = true;
      });
    }

    trigger.addEventListener("keydown", (e) => {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        openedByPointer = false;
        enterFirstOnOpen = true;
        try {
          if (!menu.matches(":popover-open")) {
            try {
              menu.showPopover({ source: trigger });
            } catch {
              menu.showPopover();
            }
          } else {
            const first = items()[0];
            if (first) first.focus();
          }
        } catch {}
      }
    });

    menu.addEventListener("toggle", (e) => {
      const open = e.newState === "open";
      trigger.setAttribute("aria-expanded", String(open));
      if (open) {
        if (enterFirstOnOpen && !openedByPointer) {
          const first = items()[0];
          if (first) first.focus();
        }
      }
      openedByPointer = false;
      enterFirstOnOpen = false;
    });

    if (list && !("focusGroup" in HTMLElement.prototype)) {
      list.setAttribute("role", "menu");
      items().forEach((item) => {
        if (!item.hasAttribute("role")) item.setAttribute("role", "menuitem");
      });
      list.addEventListener(
        "keydown",
        (e) => {
          if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(e.key)) return;
          const all = items();
          if (!all.length) return;
          const current = all.indexOf(document.activeElement);
          const next =
            e.key === "Home"
              ? 0
              : e.key === "End"
                ? all.length - 1
                : current < 0
                  ? 0
                  : (current + (e.key === "ArrowUp" ? -1 : 1) + all.length) % all.length;
          e.preventDefault();
          e.stopImmediatePropagation();
          all[next].focus({ preventScroll: true });
        },
        true
      );
    }

    menu.addEventListener("keydown", (e) => {
      if (e.key === "Tab") {
        closePopoverMenu(menuId);
      }
    });

    menu.addEventListener("click", (e) => {
      if (e.target && e.target.closest && e.target.closest(".app-menu-item")) {
        closePopoverMenu(menuId);
      }
    });
  }

  function openPrivacyModal() {
    document.querySelectorAll(".info-popover[popover]").forEach((pop) => {
      try {
        if (pop.matches && pop.matches(":popover-open") && typeof pop.hidePopover === "function") {
          pop.hidePopover();
        }
      } catch {}
    });
    const modal = el("privacy-modal");
    if (modal) modal.hidden = false;
  }

  function closePrivacyModal() {
    const modal = el("privacy-modal");
    if (modal) modal.hidden = true;
  }

  let windowSaveTimer = 0;
  function saveWindowStateSoon() {
    clearTimeout(windowSaveTimer);
    windowSaveTimer = setTimeout(() => {
      const app = api();
      if (app && app.SaveWindowState) app.SaveWindowState().catch(() => {});
    }, 800);
  }

  let lastUnmappedKey = "";
  function renderUnmappedKills(list) {
    const box = el("unmapped-kills");
    if (!box) return;
    if (!list.length) {
      box.hidden = true;
      lastUnmappedKey = "";
      return;
    }
    box.hidden = false;
    el("unmapped-kills-summary").textContent = `Unmapped kill reports (${list.length})`;
    const key = list.map((u) => `${u.kind}:${u.signature}:${u.reason}`).join("|");
    if (key === lastUnmappedKey) return;
    lastUnmappedKey = key;
    const host = el("unmapped-kills-list");
    host.textContent = "";
    for (const u of list) {
      const item = document.createElement("div");
      item.className = "diag-item";
      const title = document.createElement("strong");
      title.textContent = `${u.kind || "report"} · ${u.reason}`;
      const meta = document.createElement("div");
      meta.className = "mono muted small";
      meta.textContent = `schema ${u.signature} · fields: ${(u.fields || []).join(", ") || "(none)"}`;
      const pre = document.createElement("pre");
      pre.className = "mono";
      pre.textContent = u.sample || "";
      item.append(title, meta, pre);
      host.appendChild(item);
    }
  }

  async function copyText(text, feedbackBtn) {
    try {
      await navigator.clipboard.writeText(text);
      if (feedbackBtn) {
        const prev = feedbackBtn.textContent;
        feedbackBtn.textContent = "Copied";
        setTimeout(() => { feedbackBtn.textContent = prev; }, 1500);
      }
    } catch (err) {
      logClientError(`clipboard copy failed: ${err}`);
    }
  }

  function formatLogText(view, redacted) {
    if (!view || view.missing) return "";
    const prefix = view.truncated ? "… (older entries omitted)\n" : "";
    const body = redacted ? (view.redactedText || "") : (view.text || "");
    return prefix + (body || "(log is empty)");
  }

  function renderLogsPreview() {
    const textEl = el("logs-text");
    const rawBtn = el("btn-logs-view-raw");
    const redactedBtn = el("btn-logs-view-redacted");
    const isRedacted = logsViewMode === "redacted";
    if (rawBtn) {
      rawBtn.classList.toggle("is-active", !isRedacted);
      rawBtn.setAttribute("aria-checked", String(!isRedacted));
    }
    if (redactedBtn) {
      redactedBtn.classList.toggle("is-active", isRedacted);
      redactedBtn.setAttribute("aria-checked", String(isRedacted));
    }
    if (!latestLogsView) return;
    if (latestLogsView.missing) {
      textEl.textContent = "No log file has been written yet.";
      return;
    }
    textEl.textContent = formatLogText(latestLogsView, isRedacted);
    textEl.scrollTop = textEl.scrollHeight;
  }

  async function loadLogs() {
    const textEl = el("logs-text");
    textEl.textContent = "Loading…";
    try {
      const view = await api().GetLogs();
      latestLogsView = view;
      el("logs-path").textContent = view.path || "";
      renderLogsPreview();
    } catch (err) {
      latestLogsView = null;
      textEl.textContent = `Could not read the log file: ${err}`;
    }
  }

  function closeLogs() {
    closePopoverMenu("logs-menu");
    el("logs-modal").hidden = true;
  }

  // SITREP pre-fill: fields the user has edited are never overwritten.
  const sitrepDirty = new Set();
  const sitrepFields = ["sitrep-fact", "sitrep-subject", "sitrep-assembly", "sitrep-time"];
  let sitrepRefreshing = false;
  let lastSitrepKey = "";

  function sitrepPanelVisible() {
    const section = document.querySelector('section.card[data-panel="sitrep"]');
    return !document.hidden && !!section && !section.classList.contains("is-collapsed");
  }

  function applySitrepField(id, value) {
    const input = el(id);
    if (!value || sitrepDirty.has(id)) return;
    input.value = value;
    if (id !== "sitrep-time") input.classList.add("field-suggested");
  }

  async function refreshSitrepSuggestion() {
    const app = api();
    if (!app || !app.GetSitrepSuggestion || sitrepRefreshing || !sitrepPanelVisible()) return;
    sitrepRefreshing = true;
    try {
      const s = await app.GetSitrepSuggestion();
      applySitrepField("sitrep-time", s.observedAtIso);
      const note = el("sitrep-prefill-note");
      if (s.available) {
        applySitrepField("sitrep-fact", s.fact);
        applySitrepField("sitrep-assembly", s.assemblyId);
        note.textContent = `Pre-filled from nearby objects and visible structures (${(s.sightings || []).length} found). Edit freely — your changes are kept.`;
      } else {
        note.textContent = s.reason || "";
      }
      note.hidden = !note.textContent;
    } catch (err) {
      logClientError(`sitrep pre-fill failed: ${err}`);
    } finally {
      sitrepRefreshing = false;
    }
  }

  function maybeRefreshSitrepOnChange(sync) {
    const key = `${sync.selectedCharacter || ""}|${sync.selectedPaired}|${sync.currentSystemName || ""}`;
    if (key === lastSitrepKey) return;
    lastSitrepKey = key;
    refreshSitrepSuggestion();
  }

  async function init() {
    applyUIScale(loadSavedUIScale());
    setDefaultSitrepTime();
    initInfoToggletips();
    initPopupMenu("btn-app-menu", "app-menu");
    initPopupMenu("btn-logs-menu", "logs-menu");

    window.addEventListener("keydown", (e) => {
      if (!(e.ctrlKey || e.metaKey) || e.altKey) return;
      if (e.key === "+" || e.key === "=" || e.code === "NumpadAdd") {
        e.preventDefault();
        applyUIScale(currentUIScale + UI_SCALE_STEP);
      } else if (e.key === "-" || e.key === "_" || e.code === "NumpadSubtract") {
        e.preventDefault();
        applyUIScale(currentUIScale - UI_SCALE_STEP);
      } else if (e.key === "0" || e.code === "Numpad0") {
        e.preventDefault();
        applyUIScale(1.0);
      }
    });

    if (el("version-label")) {
      el("version-label").addEventListener("click", handleManualUpdateCheck);
    }

    const openArsenal = async (event) => {
      if (event.type === "auxclick" && event.button !== 1) return;
      event.preventDefault();
      try {
        await api().OpenArsenal();
      } catch (err) {
        console.error("Could not open Reapers Arsenal:", err);
      }
    };
    el("origin-label").addEventListener("click", openArsenal);
    el("origin-label").addEventListener("auxclick", openArsenal);

    el("btn-login").addEventListener("click", async () => {
      try {
        transientAuthError = "";
        const st = await api().Login();
        render(st);
      } catch (err) {
        transientAuthError = String(err);
        renderNotices(latestState);
      }
    });

    el("btn-cancel-login").addEventListener("click", async () => {
      render(await api().CancelLogin());
    });
    el("btn-logout").addEventListener("click", async () => {
      try {
        transientAuthError = "";
        dismissedLogoutAt = "";
        const st = await api().Logout();
        render(st);
      } catch (err) {
        try {
          const st = await api().GetState();
          if (st && st.lastLogout) {
            render(st);
            return;
          }
        } catch {}
        transientAuthError = String(err);
        renderNotices(latestState);
      }
    });

    el("btn-quit").addEventListener("click", async () => {
      const btn = el("btn-quit");
      btn.disabled = true;
      try {
        if (api() && api().Quit) {
          await api().Quit();
        }
      } finally {
        btn.disabled = false;
      }
    });

    document.querySelectorAll("section.card[data-panel] .card-toggle").forEach((btn) => {
      btn.addEventListener("click", () => {
        const section = btn.closest("section.card[data-panel]");
        if (!section) return;
        const willCollapse = !section.classList.contains("is-collapsed");
        setPanelCollapsed(section, willCollapse);
        panelManualState.set(section.dataset.panel, willCollapse ? "closed" : "open");
      });
    });

    window.addEventListener("resize", schedulePanelLayout);

    el("game-char-select").addEventListener("change", async (e) => {
      const st = await api().SelectGameCharacter(e.target.value);
      render(st);
    });

    el("btn-choose-cli").addEventListener("click", async () => {
      const btn = el("btn-choose-cli");
      btn.disabled = true;
      try {
        transientSyncError = "";
        const st = await api().ChooseGhostCLI();
        render(st);
      } catch (err) {
        transientSyncError = "Failed to select GhostProtocol CLI: " + err;
        renderNotices(latestState);
      } finally {
        btn.disabled = !!(latestState && latestState.cliEnvOverride);
      }
    });

    el("btn-reset-cli").addEventListener("click", async () => {
      const btn = el("btn-reset-cli");
      btn.disabled = true;
      try {
        transientSyncError = "";
        const st = await api().ResetGhostCLI();
        render(st);
      } catch (err) {
        transientSyncError = "Failed to reset GhostProtocol CLI: " + err;
        renderNotices(latestState);
      } finally {
        btn.disabled = false;
      }
    });

    el("btn-pair").addEventListener("click", async () => {
      const btn = el("btn-pair");
      btn.disabled = true;
      btn.textContent = "Approve in game…";
      try {
        transientSyncError = "";
        const st = await api().PairGhostProtocol(el("game-char-select").value);
        render(st);
      } catch (err) {
        transientSyncError = "Pairing failed: " + err;
        renderNotices(latestState);
      } finally {
        btn.disabled = false;
        btn.textContent = "Pair (observe)";
      }
    });

    el("btn-pause").addEventListener("click", async () => {
      const paused = !(latestState && latestState.sync && latestState.sync.paused);
      const st = await api().SetSyncPaused(paused);
      render(st);
    });

    el("btn-sync-now").addEventListener("click", async () => {
      const st = await api().SyncNow();
      render(st);
    });

    if (el("btn-rearm")) {
      el("btn-rearm").addEventListener("click", () => handleRearmSync(el("btn-rearm")));
    }
    if (el("btn-notice-prev")) {
      el("btn-notice-prev").addEventListener("click", () => stepNotice(-1));
    }
    if (el("btn-notice-next")) {
      el("btn-notice-next").addEventListener("click", () => stepNotice(1));
    }

    el("btn-inspect-fit").addEventListener("click", async () => {
      setAlert(el("fit-feedback"), "Inspecting ship telemetry…", "info");
      try {
        const insp = await api().InspectCurrentFit({
          name: el("fit-name").value,
          notes: el("fit-notes").value,
        });
        renderFitShowInfo(insp.shipShowInfo || null);
        if (insp.canSubmit) {
          setAlert(
            el("fit-feedback"),
            `Ready to submit: ${formatInspectionSummary(insp)}.`,
            "ok"
          );
        } else {
          setAlert(
            el("fit-feedback"),
            insp.deferredReason || "Unable to map current ship fit.",
            "warn"
          );
        }
      } catch (err) {
        renderFitShowInfo(null);
        setAlert(el("fit-feedback"), String(err), "error");
      }
    });

    el("btn-preview-fit").addEventListener("click", async () => {
      if (!window.ReapersFitPreview) {
        setAlert(el("fit-feedback"), "3D preview renderer failed to load.", "error");
        return;
      }
      setAlert(el("fit-feedback"), "Loading 3D preview from live telemetry…", "info");
      try {
        const insp = await api().InspectCurrentFit({
          name: el("fit-name").value,
          notes: el("fit-notes").value,
        });
        renderFitShowInfo(insp.shipShowInfo || null);
        if (!insp.canSubmit || !insp.payload) {
          setAlert(
            el("fit-feedback"),
            insp.deferredReason || "Unable to map current ship fit.",
            "warn"
          );
          return;
        }
        const catalog = await loadCatalog();
        closePreviewModal();
        el("fit-preview-title").textContent = insp.payload.name || insp.assemblyName;
        el("fit-preview-meta").textContent = formatInspectionSummary(insp);
        el("fit-preview-modal").hidden = false;
        activePreview = window.ReapersFitPreview.mount(el("fit-preview-canvas"), catalog, insp.payload);
        setAlert(el("fit-feedback"), `Previewing ${formatInspectionSummary(insp)}.`, "ok");
      } catch (err) {
        closePreviewModal();
        setAlert(el("fit-feedback"), String(err), "error");
      }
    });

    el("btn-preview-reset").addEventListener("click", () => {
      if (activePreview) activePreview.resetView();
    });
    el("btn-preview-close").addEventListener("click", closePreviewModal);
    el("fit-preview-modal").addEventListener("click", (e) => {
      if (e.target === el("fit-preview-modal")) closePreviewModal();
    });
    window.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && !el("fit-preview-modal").hidden) closePreviewModal();
    });

    el("fit-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      setAlert(el("fit-feedback"), "Submitting current fit…", "info");
      try {
        const saved = await api().SubmitCurrentFit({
          name: el("fit-name").value,
          notes: el("fit-notes").value,
        });
        setAlert(el("fit-feedback"), `Saved fitting "${saved.name}" (id ${saved.id}).`, "ok");
      } catch (err) {
        setAlert(el("fit-feedback"), String(err), "error");
      }
    });

    el("sitrep-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      setAlert(el("sitrep-feedback"), "Submitting SITREP…", "info");
      try {
        const locationSystemId =
          (latestState && latestState.sync && latestState.sync.currentSystemRecordId) || "";
        const receipt = await api().SubmitSitrep({
          locationSystemId,
          subjectName: el("sitrep-subject").value,
          assemblyId: el("sitrep-assembly").value,
          observedFact: el("sitrep-fact").value,
          observedAtIso: el("sitrep-time").value,
          evidenceNote: el("sitrep-evidence").value,
        });
        setAlert(
          el("sitrep-feedback"),
          `SITREP #${receipt.reportSeq} submitted (status: ${receipt.status}).`,
          "ok"
        );
        el("sitrep-fact").value = "";
        el("sitrep-subject").value = "";
        el("sitrep-assembly").value = "";
        el("sitrep-evidence").value = "";
        el("sitrep-time").value = new Date().toISOString().slice(0, 16);
        sitrepDirty.clear();
        sitrepFields.forEach((id) => el(id).classList.remove("field-suggested"));
        refreshSitrepSuggestion();
      } catch (err) {
        setAlert(el("sitrep-feedback"), String(err), "error");
      }
    });

    if (window.runtime && window.runtime.EventsOn) {
      window.runtime.EventsOn("state:updated", render);
    }
    sitrepFields.forEach((id) => {
      el(id).addEventListener("input", () => {
        sitrepDirty.add(id);
        el(id).classList.remove("field-suggested");
      });
    });
    armSitrepTimer(60);

    el("btn-settings").addEventListener("click", openSettings);
    el("btn-settings-close").addEventListener("click", closeSettings);
    el("btn-settings-cancel").addEventListener("click", closeSettings);
    el("settings-modal").addEventListener("click", (e) => {
      if (e.target === el("settings-modal")) closeSettings();
    });
    el("settings-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      try {
        const st = await api().SaveSettings(readSettingsForm());
        render(st);
        closeSettings();
      } catch (err) {
        setAlert(el("settings-feedback"), String(err), "error");
      }
    });
    el("btn-settings-reset").addEventListener("click", async () => {
      try {
        const st = await api().ResetSettings();
        render(st);
        fillSettingsForm(st.settings);
        setAlert(el("settings-feedback"), "Defaults restored.", "ok");
      } catch (err) {
        setAlert(el("settings-feedback"), String(err), "error");
      }
    });
    window.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && !el("settings-modal").hidden) closeSettings();
    });

    window.addEventListener("resize", saveWindowStateSoon);
    window.addEventListener("blur", saveWindowStateSoon);

    if (el("btn-privacy")) el("btn-privacy").addEventListener("click", openPrivacyModal);
    if (el("btn-privacy-close")) el("btn-privacy-close").addEventListener("click", closePrivacyModal);
    if (el("btn-privacy-done")) el("btn-privacy-done").addEventListener("click", closePrivacyModal);
    if (el("privacy-modal")) {
      el("privacy-modal").addEventListener("click", (e) => {
        if (e.target === el("privacy-modal")) closePrivacyModal();
      });
    }
    document.querySelectorAll(".js-open-privacy").forEach((btn) => {
      btn.addEventListener("click", openPrivacyModal);
    });
    document.querySelectorAll(".js-open-arsenal-privacy").forEach((btn) => {
      btn.addEventListener("click", async () => {
        try {
          await api().OpenPrivacyNotice();
        } catch (err) {
          logClientError(`open privacy notice failed: ${err}`);
        }
      });
    });
    document.querySelectorAll(".js-open-account-connections").forEach((btn) => {
      btn.addEventListener("click", async () => {
        try {
          await api().OpenAccountConnections();
        } catch (err) {
          logClientError(`open account connections failed: ${err}`);
        }
      });
    });
    window.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && el("privacy-modal") && !el("privacy-modal").hidden) closePrivacyModal();
    });

    el("btn-logs").addEventListener("click", () => {
      el("logs-modal").hidden = false;
      loadLogs();
    });
    if (el("btn-logs-view-raw")) {
      el("btn-logs-view-raw").addEventListener("click", () => {
        logsViewMode = "raw";
        renderLogsPreview();
      });
    }
    if (el("btn-logs-view-redacted")) {
      el("btn-logs-view-redacted").addEventListener("click", () => {
        logsViewMode = "redacted";
        renderLogsPreview();
      });
    }
    el("btn-logs-refresh").addEventListener("click", loadLogs);
    el("btn-logs-copy-redacted").addEventListener("click", (e) => {
      if (!latestLogsView || latestLogsView.missing) return;
      copyText(formatLogText(latestLogsView, true), e.currentTarget);
    });
    el("btn-logs-copy-raw").addEventListener("click", (e) => {
      if (!latestLogsView || latestLogsView.missing) return;
      copyText(formatLogText(latestLogsView, false), e.currentTarget);
    });
    el("btn-logs-close").addEventListener("click", closeLogs);
    el("btn-logs-folder").addEventListener("click", async () => {
      try {
        await api().OpenLogFolder();
      } catch (err) {
        el("logs-text").textContent += `\nCould not open the log folder: ${err}`;
      }
    });
    el("logs-modal").addEventListener("click", (e) => {
      if (e.target === el("logs-modal")) closeLogs();
    });
    window.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && !el("logs-modal").hidden) closeLogs();
    });
    el("btn-copy-unmapped").addEventListener("click", (e) => {
      const list = (latestState && latestState.sync && latestState.sync.unmappedKills) || [];
      copyText(JSON.stringify(list, null, 2), e.currentTarget);
    });
    el("btn-pause-status").addEventListener("click", async () => {
      const isPaused = latestState && latestState.telemetry && latestState.telemetry.paused;
      if (isPaused) {
        render(await api().ResumeTelemetryStatus());
      } else {
        const dur = el("telemetry-pause-duration").value || "1h";
        render(await api().PauseTelemetryStatus(dur));
      }
    });
    el("btn-enable-telemetry").addEventListener("click", async () => {
      try {
        transientTelemetryError = "";
        render(await api().AcceptTelemetryUpgrade());
      } catch (err) {
        transientTelemetryError = String(err);
        renderNotices(latestState);
      }
    });
    el("btn-rearm-telemetry").addEventListener("click", () => handleRearmTelemetry(el("btn-rearm-telemetry")));
    el("btn-telemetry-upgrade-accept").addEventListener("click", async () => {
      el("telemetry-upgrade-modal").hidden = true;
      try {
        transientTelemetryError = "";
        render(await api().AcceptTelemetryUpgrade());
      } catch (err) {
        transientTelemetryError = String(err);
        renderNotices(latestState);
      }
    });
    el("btn-telemetry-upgrade-later").addEventListener("click", async () => {
      render(await api().DismissTelemetryUpgrade());
    });
    if (api()) {
      const initial = await api().GetState();
      render(initial);
    }
    schedulePanelLayout();
  }

  window.addEventListener("DOMContentLoaded", init);
})();
