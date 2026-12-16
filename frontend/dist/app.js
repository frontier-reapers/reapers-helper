(() => {
  const el = (id) => document.getElementById(id);
  let latestState = null;
  let cachedCatalog = null;
  let activePreview = null;
  const panelManualState = new Map();
  let layoutRafId = 0;

  function api() {
    return window.go && window.go.main && window.go.main.App;
  }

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
    if (insp.skippedModules && insp.skippedModules.length > 0) {
      parts.push(`${insp.skippedModules.length} skipped`);
    }
    return `${insp.assemblyName} (${parts.join(", ")})`;
  }

  function render(state) {
    latestState = state;
    if (!state) return;

    const verEl = el("version-label");
    if (verEl) {
      verEl.textContent = state.version || "dev";
    }
    el("origin-label").textContent = state.origin || "";

    const upd = state.update || {};
    const updBanner = el("update-banner");
    if (updBanner) {
      if (upd.state === "downloading" || upd.state === "applying" || upd.state === "restarting") {
        setAlert(updBanner, upd.message || "Updating Reapers Helper…", "info");
        updBanner.classList.add("update-banner");
      } else if (upd.state === "updated") {
        setAlert(updBanner, upd.message || "Update installed — please restart Reapers Helper.", "ok");
        updBanner.classList.add("update-banner");
      } else if (upd.state === "error") {
        setAlert(
          updBanner,
          upd.error ? `Auto-update error: ${upd.error}` : (upd.message || "Auto-update failed."),
          "warn"
        );
        updBanner.classList.add("update-banner");
      } else {
        setAlert(updBanner, "", "info");
        updBanner.classList.add("update-banner");
      }
    }

    const badge = el("api-badge");
    if (state.connected) {
      badge.textContent = "Connected";
      badge.className = "badge badge-ok";
    } else if (state.authBusy) {
      badge.textContent = "Signing in…";
      badge.className = "badge badge-off";
    } else {
      badge.textContent = "Disconnected";
      badge.className = "badge badge-off";
    }

    el("btn-login").hidden = state.connected;
    el("btn-login").disabled = state.authBusy;
    el("btn-logout").hidden = !state.connected;

    setAlert(el("auth-error"), state.authError || "", "error");
    el("mismatch-warning").hidden = !state.characterMismatch;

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
    const circuitBanner = el("circuit-banner");
    if (circuitBanner) {
      circuitBanner.hidden = !circuitOpen;
      const detailEl = el("circuit-banner-detail");
      if (detailEl) {
        if (circuitOpen) {
          const countLabel = `${sync.consecutiveFailures || 0}/${sync.maxFailures || 5} consecutive failures`;
          const errDetail = sync.circuitError || sync.lastError || "";
          detailEl.textContent = errDetail ? `${countLabel}: ${errDetail}` : countLabel;
        } else {
          detailEl.textContent = "";
        }
      }
    }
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
    const ghostHelpEl = el("ghost-enable-help");
    const clients = sync.gameClients || [];
    sel.innerHTML = "";
    if (clients.length === 0) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = sync.clientRunning
        ? "In-game go to Settings → Ghost Protocol and check 'Allow external programs'"
        : "Client not open";
      sel.appendChild(opt);
      sel.title = opt.textContent;
      sel.disabled = true;
      if (ghostHelpEl) ghostHelpEl.hidden = !(sync.clientRunning && sync.cliExists);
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
      if (ghostHelpEl) ghostHelpEl.hidden = true;
    }

    const btnPair = el("btn-pair");
    btnPair.hidden = !(sync.clientRunning && sync.selectedCharacter && !sync.selectedPaired);
    btnPair.disabled = circuitOpen;

    el("sync-message").textContent = sync.syncing
      ? (sync.lastSyncMessage || "Syncing with Reapers Arsenal…")
      : (sync.lastSyncMessage || "Idle");
    setAlert(el("sync-error"), sync.lastError || "", "error");
    setAlert(el("killmail-note"), sync.killmailNote || "", "info");

    const btnRearm = el("btn-rearm");
    if (btnRearm) btnRearm.hidden = !circuitOpen;
    el("btn-pause").textContent = sync.paused ? "Resume" : "Pause";
    const btnSyncNow = el("btn-sync-now");
    btnSyncNow.disabled = !!(sync.syncing || circuitOpen);
    btnSyncNow.title = circuitOpen ? "Circuit breaker open — click Re-arm to retry" : "";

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

    el("sitrep-system-pill").textContent = sync.currentSystemName
      ? `System: ${sync.currentSystemName}`
      : "System: none";

    const canSubmit = state.connected;
    const fitReady = sync.clientRunning && sync.selectedPaired && !circuitOpen;
    el("btn-submit-sitrep").disabled = !canSubmit;
    el("btn-submit-fit").disabled = !(canSubmit && fitReady);
    el("btn-inspect-fit").disabled = !fitReady;
    el("btn-preview-fit").disabled = !fitReady;
    schedulePanelLayout();
  }

  async function init() {
    setDefaultSitrepTime();

    el("btn-login").addEventListener("click", async () => {
      try {
        const st = await api().Login();
        render(st);
      } catch (err) {
        setAlert(el("auth-error"), String(err), "error");
      }
    });

    el("btn-logout").addEventListener("click", async () => {
      try {
        const st = await api().Logout();
        render(st);
      } catch (err) {
        setAlert(el("auth-error"), String(err), "error");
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
        const st = await api().ChooseGhostCLI();
        render(st);
      } catch (err) {
        setAlert(el("sync-error"), "Failed to select GhostProtocol CLI: " + err, "error");
      } finally {
        btn.disabled = !!(latestState && latestState.cliEnvOverride);
      }
    });

    el("btn-reset-cli").addEventListener("click", async () => {
      const btn = el("btn-reset-cli");
      btn.disabled = true;
      try {
        const st = await api().ResetGhostCLI();
        render(st);
      } catch (err) {
        setAlert(el("sync-error"), "Failed to reset GhostProtocol CLI: " + err, "error");
      } finally {
        btn.disabled = false;
      }
    });

    el("btn-pair").addEventListener("click", async () => {
      const btn = el("btn-pair");
      btn.disabled = true;
      btn.textContent = "Approve in game…";
      try {
        const st = await api().PairGhostProtocol(el("game-char-select").value);
        render(st);
      } catch (err) {
        setAlert(el("sync-error"), "Pairing failed: " + err, "error");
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

    const handleRearm = async () => {
      const btnCard = el("btn-rearm");
      const btnBanner = el("btn-rearm-banner");
      if (btnCard) btnCard.disabled = true;
      if (btnBanner) btnBanner.disabled = true;
      try {
        const st = await api().RearmSync();
        render(st);
      } catch (err) {
        setAlert(el("sync-error"), "Failed to re-arm sync: " + err, "error");
      } finally {
        if (btnCard) btnCard.disabled = false;
        if (btnBanner) btnBanner.disabled = false;
      }
    };
    if (el("btn-rearm")) {
      el("btn-rearm").addEventListener("click", handleRearm);
    }
    if (el("btn-rearm-banner")) {
      el("btn-rearm-banner").addEventListener("click", handleRearm);
    }

    el("btn-inspect-fit").addEventListener("click", async () => {
      setAlert(el("fit-feedback"), "Inspecting ship telemetry…", "info");
      try {
        const insp = await api().InspectCurrentFit({
          name: el("fit-name").value,
          notes: el("fit-notes").value,
        });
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
      } catch (err) {
        setAlert(el("sitrep-feedback"), String(err), "error");
      }
    });

    if (window.runtime && window.runtime.EventsOn) {
      window.runtime.EventsOn("state:updated", render);
    }
    if (api()) {
      const initial = await api().GetState();
      render(initial);
    }
    schedulePanelLayout();
  }

  window.addEventListener("DOMContentLoaded", init);
})();
