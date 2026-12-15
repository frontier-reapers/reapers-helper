(() => {
  const el = (id) => document.getElementById(id);
  let latestState = null;

  function api() {
    return window.go && window.go.main && window.go.main.App;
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
      return;
    }
    node.hidden = false;
    node.textContent = text;
    node.className = "alert alert-" + (kind || "info");
  }

  function setDefaultSitrepTime() {
    const input = el("sitrep-time");
    if (!input.value) {
      const now = new Date();
      input.value = now.toISOString().slice(0, 16);
    }
  }

  function render(state) {
    latestState = state;
    if (!state) return;

    el("origin-label").textContent = state.origin || "";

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

    const sel = el("game-char-select");
    const clients = sync.gameClients || [];
    sel.innerHTML = "";
    if (clients.length === 0) {
      const opt = document.createElement("option");
      opt.value = "";
      opt.textContent = sync.clientRunning ? "No logged-in character" : "Client not open";
      sel.appendChild(opt);
      sel.disabled = true;
    } else {
      clients.forEach((c) => {
        const opt = document.createElement("option");
        opt.value = c.characterName;
        opt.textContent = `${c.characterName} (${c.paired ? "paired" : "unpaired"})`;
        if (c.characterName === sync.selectedCharacter) opt.selected = true;
        sel.appendChild(opt);
      });
      sel.disabled = false;
    }

    const btnPair = el("btn-pair");
    btnPair.hidden = !(sync.clientRunning && sync.selectedCharacter && !sync.selectedPaired);

    el("sync-message").textContent = sync.syncing
      ? "Syncing with Reapers Arsenal…"
      : (sync.lastSyncMessage || "Idle");
    setAlert(el("sync-error"), sync.lastError || "", "error");
    setAlert(el("killmail-note"), sync.killmailNote || "", "info");

    el("btn-pause").textContent = sync.paused ? "Resume" : "Pause";
    el("btn-sync-now").disabled = !!sync.syncing;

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
    el("btn-submit-sitrep").disabled = !canSubmit;
    el("btn-submit-fit").disabled = !(canSubmit && sync.clientRunning && sync.selectedPaired);
    el("btn-inspect-fit").disabled = !(sync.clientRunning && sync.selectedPaired);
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

    el("game-char-select").addEventListener("change", async (e) => {
      const st = await api().SelectGameCharacter(e.target.value);
      render(st);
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

    el("btn-inspect-fit").addEventListener("click", async () => {
      setAlert(el("fit-feedback"), "Inspecting ship telemetry…", "info");
      try {
        const insp = await api().InspectCurrentFit({
          name: el("fit-name").value,
          notes: el("fit-notes").value,
          assemblyOverride: el("fit-template").value,
        });
        if (insp.canSubmit) {
          setAlert(
            el("fit-feedback"),
            `Ready to submit: ${insp.assemblyName} (${insp.mappedItems.length} mapped modules, ${insp.sectionCount} sections).`,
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

    el("fit-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      setAlert(el("fit-feedback"), "Submitting current fit…", "info");
      try {
        const saved = await api().SubmitCurrentFit({
          name: el("fit-name").value,
          notes: el("fit-notes").value,
          assemblyOverride: el("fit-template").value,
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
  }

  window.addEventListener("DOMContentLoaded", init);
})();
