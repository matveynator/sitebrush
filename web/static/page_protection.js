function protectionRequest(pagePath, command) {
  return new Promise(function exchange(resolve, reject) {
    const endpoint = new URL(pagePath, location.origin);
    endpoint.protocol = location.protocol === "https:" ? "wss:" : "ws:";
    endpoint.search = "?page_password=manage";
    const socket = new WebSocket(endpoint);
    socket.onopen = () => socket.send(JSON.stringify(command));
    socket.onmessage = function receive(message) {
      try {
        const response = JSON.parse(message.data);
        if (response.error) throw new Error(response.error);
        resolve(response);
      } catch (error) {
        reject(error);
      } finally {
        socket.close();
      }
    };
    socket.onclose = () => reject(new Error("WebSocket closed"));
    socket.onerror = () => reject(new Error("WebSocket unavailable"));
  });
}

export function openPageProtection(pagePath, csrf, labels) {
  const existing = document.getElementById("SiteBrushPageProtection");
  if (existing) return;
  const host = document.createElement("div");
  host.id = "SiteBrushPageProtection";
  host.dataset.sitebrushOwned = "true";
  const shadow = host.attachShadow({mode:"open"});
  const stylesheet = document.createElement("style");
  stylesheet.textContent = "SITEBRUSH_PAGE_PROTECTION_SHARED_STYLES";
  shadow.append(stylesheet);
  document.body.append(host);

  const model = {protected:null, links:[], draft:null, selectedID:"", busy:false};
  function element(parent, tag, content = "", className = "") {
    const control = document.createElement(tag);
    if (className) control.className = className;
    if (content) control.textContent = content;
    parent.append(control);
    return control;
  }
  const dialog = element(shadow, "dialog", "", "technical-page");
  dialog.setAttribute("aria-labelledby", "protection-title");
  const form = element(dialog, "form");
  const controls = element(form, "fieldset");
  const header = element(controls, "header");
  const lock = element(header, "img");
  lock.src = "/p/static/lock.png";
  lock.alt = "";
  const heading = element(header, "div");
  element(heading, "h2", labels.link_title).id = "protection-title";
  element(heading, "small", pagePath);
  const passwordLabel = element(controls, "label");
  const passwordCaption = element(passwordLabel, "span", labels.billing_password);
  const password = element(passwordLabel, "input");
  password.type = "password";
  password.autocomplete = "new-password";
  const advanced = element(controls, "details", "", "advanced");
  element(advanced, "summary", labels.link_advanced);
  const panel = element(advanced, "div");
  const feedback = element(form, "p", "", "error");
  feedback.setAttribute("role", "status");
  const footer = element(controls, "footer");
  const remove = button(footer, labels.menu_remove_password_protection, async () => {
    if (!window.confirm(labels.confirm_remove_password_protection)) return;
    await request("remove");
    dialog.close();
  }, "btn btn-outline-danger remove");
  remove.hidden = true;
  button(footer, labels.tree_close, () => dialog.close());
  const save = element(footer, "button", labels.edit_save, "btn btn-primary");
  save.type = "submit";
  dialog.addEventListener("close", () => host.remove());
  dialog.addEventListener("cancel", event => { if (model.busy) event.preventDefault(); });

  function request(action, fields = {}) {
    return protectionRequest(pagePath, {action, csrf, ...fields});
  }
  async function run(operation) {
    if (model.busy) return;
    model.busy = true;
    controls.disabled = true;
    feedback.textContent = "";
    try {
      await operation();
    } catch (error) {
      feedback.textContent = error.message;
    } finally {
      model.busy = false;
      controls.disabled = false;
    }
  }
  function button(parent, caption, operation, className = "btn btn-outline-secondary") {
    const control = element(parent, "button", caption, className);
    control.type = "button";
    control.onclick = () => run(operation);
    return control;
  }
  function active(grant) {
    return !grant.Revoked && (!grant.Expires || grant.Expires * 1000 > Date.now());
  }
  async function newDraft() {
    const preview = await request("preview");
    model.draft = {ID:preview.id, Token:preview.token, Name:"", term:"forever"};
  }
  function displayProtectionState() {
    remove.hidden = !model.protected;
    passwordCaption.textContent = model.protected ? labels.profile_new_password : labels.billing_password;
  }
  async function loadLinks(selectedToken) {
    Object.assign(model, await request("show"));
    displayProtectionState();
    if (selectedToken) model.selectedID = model.links.find(grant => grant.Token === selectedToken)?.ID || "";
    if (!model.links.some(active) && !model.draft) await newDraft();
    renderPanel();
  }
  advanced.ontoggle = () => {
    if (advanced.open) run(() => loadLinks());
  };
  form.onsubmit = event => {
    event.preventDefault();
    run(async () => {
      if (!password.value.trim()) { password.focus(); password.reportValidity(); return; }
      const draft = model.draft;
      await request("protect", {password:password.value, term:draft?.term || "forever",
        name:draft?.Name || "", draftID:draft?.ID || ""});
      password.value = "";
      if (!advanced.open) { dialog.close(); return; }
      if (!model.protected) model.draft = null;
      await loadLinks();
    });
  };
  function formatTerm(count, unit) {
    return new Intl.NumberFormat(navigator.language, {style:"unit", unit, unitDisplay:"long"}).format(count);
  }
  function grantTerm(grant) {
    if (!grant.Expires) return "forever";
    const seconds = grant.Expires - grant.Created;
    return seconds === 3600 ? "hour" : String(Math.round(seconds / 86400));
  }
  function expiryControl(parent, grant, draft) {
    const group = element(parent, "label", labels.link_term);
    const select = element(group, "select");
    const presets = [["forever",labels.link_forever],["hour",formatTerm(1,"hour")],
      ...[1,7,30].map(days => [String(days),formatTerm(days,"day")]),["days",labels.files_access_days_placeholder]];
    for (const [code, caption] of presets) element(select, "option", caption).value = code;
    const term = draft ? grant.term : grantTerm(grant);
    select.value = presets.some(([code]) => code === term) ? term : "days";
    const custom = element(group, "input");
    custom.type = "number";
    custom.min = "1";
    custom.max = "2147483647";
    custom.hidden = select.value !== "days";
    custom.value = custom.hidden ? "" : term;
    async function changeTerm(next) {
      if (next === term) return;
      await run(async () => {
        if (draft) {
          const preview = await request("preview");
          model.draft = {...grant, ID:preview.id, Token:preview.token, term:next};
        } else {
          const reply = await request("reissue", {id:grant.ID, name:grant.Name, term:next});
          await loadLinks(reply.token);
          return;
        }
        await loadLinks();
      });
      if (feedback.textContent) renderPanel();
    }
    select.onchange = () => {
      custom.hidden = select.value !== "days";
      if (custom.hidden) changeTerm(select.value);
      else custom.focus();
    };
    custom.onchange = () => {
      if (custom.value && custom.reportValidity()) changeTerm(custom.value);
    };
  }
  function renderToken(grant, draft) {
    const card = element(panel, "section", "", "grant");
    if (draft) {
      const field = element(card, "label", labels.link_recipient);
      const name = element(field, "input");
      name.type = "text";
      name.maxLength = 100;
      name.value = grant.Name;
      name.oninput = () => { grant.Name = name.value; };
      element(card, "small", labels.link_name_hint);
    } else {
      if (model.links.filter(active).length === 1) element(card, "h3", grant.Name || labels.link_default);
    }
    if (grant.Token) {
      const tokenLabel = element(card, "label", labels.link_token);
      const row = element(card, "div", "", "token-row");
      const token = element(row, "input", "", "token");
      token.type = "text";
      token.readOnly = true;
      token.value = grant.Token;
      token.onclick = () => token.select();
      const url = new URL(pagePath, location.origin);
      url.searchParams.set("token", grant.Token);
      // The label belongs only to the token field. Keep the copy action separate.
      tokenLabel.htmlFor = token.id = "token-" + grant.ID;
      const copy = button(row, labels.domain_settings_copy_link, async () => {
        await navigator.clipboard.writeText(url.href);
        copy.textContent = labels.files_copied;
      });
    }
    expiryControl(card, grant, draft);
    if (draft) {
      if (model.protected) {
        button(card, labels.link_issue, async () => {
          const reply = await request("issue", {name:grant.Name, term:grant.term, draftID:grant.ID});
          model.draft = null;
          await loadLinks(reply.token);
        }, "btn btn-primary");
      } else {
        element(card, "small", labels.link_pending);
      }
    } else {
      element(card, "small", labels.link_rotate_hint);
      const actions = element(card, "div", "", "actions");
      button(actions, labels.link_reissue, async () => {
        const reply = await request("reissue", {id:grant.ID, term:grantTerm(grant), name:grant.Name});
        await loadLinks(reply.token);
      });
      button(actions, labels.link_revoke, async () => {
        await request("revoke", {id:grant.ID});
        await loadLinks();
      }, "btn btn-outline-danger");
      renderCounts(card, grant);
    }
  }
  function renderCounts(parent, grant) {
    const counts = element(parent, "small", labels.link_visits + ": " + grant.Visits + " · " +
      labels.analytics_unique_visitors + ": " + grant.UniqueVisitors, "counts");
    counts.title = labels.analytics_unique_visitors_hint;
    if (!grant.UniqueVisitors) return;
    const addresses = element(parent, "details", "", "addresses");
    element(addresses, "summary", "IP");
    const list = element(addresses, "div", "", "ip-list");
    let lastAddress = "";
    async function loadAddresses() {
      const page = await request("addresses", {id:grant.ID, after:lastAddress});
      list.querySelector("button")?.remove();
      for (const address of page.addresses) {
        element(list, "code", address);
        lastAddress = address;
      }
      if (page.more) button(list, labels.account_next_page, loadAddresses);
    }
    addresses.ontoggle = () => {
      if (addresses.open && !list.childElementCount) run(loadAddresses);
    };
  }
  function renderPanel() {
    panel.replaceChildren();
    const grants = model.links.filter(active);
    if (model.draft) {
      renderToken(model.draft, true);
      if (grants.length) button(panel, labels.edit_cancel, () => { model.draft = null; renderPanel(); });
    } else if (grants.length) {
      const current = grants.find(grant => grant.ID === model.selectedID) || grants[0];
      if (grants.length > 1) {
        const recipient = element(panel, "label", labels.link_recipient);
        const choice = element(recipient, "select");
        for (const grant of grants) element(choice, "option", grant.Name || labels.link_default).value = grant.ID;
        choice.value = current.ID;
        choice.onchange = () => { model.selectedID = choice.value; renderPanel(); };
      }
      renderToken(current, false);
    }
    if (model.protected && !model.draft) {
      button(panel, labels.link_add, async () => {
        await newDraft();
        renderPanel();
        panel.querySelector(".grant:last-of-type input:not([readonly])")?.focus();
      });
    }
    const archived = model.links.filter(grant => !active(grant));
    if (archived.length) {
      const archive = element(panel, "details", "", "archive");
      element(archive, "summary", labels.domain_settings_inactive + " (" + archived.length + ")");
      for (const grant of archived) {
        element(archive, "p", (grant.Name || labels.link_default) + " · " +
          (grant.Revoked ? labels.link_revoked : labels.billing_backup_token_expired));
        renderCounts(archive, grant);
      }
    }
  }
  password.required = true;
  dialog.showModal();
  password.focus();
  request("status").then(response => {
    if (!dialog.open || model.protected !== null) return;
    model.protected = response.protected;
    displayProtectionState();
  }).catch(error => {
    if (dialog.open && model.protected === null) feedback.textContent = error.message;
  });
}
