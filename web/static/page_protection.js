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
  const overlay = document.createElement("div");
  overlay.className = "SiteBrushConfirmOverlay";
  overlay.dataset.sitebrushOwned = "true";
  const modal = document.createElement("section");
  modal.className = "SiteBrushConfirmModal SiteBrushPasswordModal";
  modal.style.cssText = "width:min(36rem,94vw);max-height:88vh;overflow:auto;overflow-wrap:anywhere";
  modal.setAttribute("role", "dialog");
  modal.setAttribute("aria-label", labels.link_title);
  overlay.append(modal);
  document.body.append(overlay);
  const model = {protected:false, links:[], token:"", busy:false};
  function element(parent, tag, content) {
    const control = document.createElement(tag);
    if (content) control.textContent = content;
    parent.append(control);
    return control;
  }
  element(modal, "h3", labels.link_title);
  element(modal, "p", pagePath);
  const controls = element(modal, "fieldset");
  const password = element(controls, "input");
  password.className = "SiteBrushPasswordInput";
  password.type = "password";
  password.autocomplete = "new-password";
  password.placeholder = labels.profile_new_password;
  const recipient = element(controls, "input");
  recipient.className = "SiteBrushPasswordInput";
  recipient.placeholder = labels.link_recipient;
  const term = element(controls, "select");
  function duration(count, unit) {
    return new Intl.NumberFormat(document.documentElement.lang || navigator.language, {style:"unit", unit, unitDisplay:"long"}).format(count);
  }
  for (const [code, caption] of [["hour",duration(1,"hour")],["1",duration(1,"day")],["7",duration(7,"day")],["30",duration(30,"day")],["days",labels.files_access_days_placeholder],["forever",labels.link_forever]]) {
    element(term, "option", caption).value = code;
  }
  const days = element(controls, "input");
  days.type = "number";
  days.min = "1";
  days.value = "1";
  days.hidden = true;
  term.onchange = () => {days.hidden = term.value !== "days";};
  const alert = element(modal, "p");
  alert.setAttribute("role", "status");
  function button(parent, caption, action) {
    const control = element(parent, "button", caption);
    control.type = "button";
    control.className = "SiteBrushConfirmButton";
    control.onclick = async function run() {
      if (model.busy) return;
      model.busy = true;
      controls.disabled = true;
      alert.textContent = "";
      try { await action(); }
      catch (error) { alert.textContent = labels.tree_load_error + " " + error.message; }
      finally { model.busy = false; controls.disabled = false; }
    };
    return control;
  }
  function request(action, extra = {}) {
    return protectionRequest(pagePath, {action, csrf, ...extra});
  }
  async function change(action, id, name) {
    const reply = await request(action, {id, name, password:action === "protect" ? password.value : "", term:term.value === "days" ? days.value : term.value});
    password.value = "";
    model.token = reply.token || "";
    renderLink();
    await refresh();
  }
  button(controls, labels.files_access_save, () => change("protect", "", recipient.value));
  const issue = button(controls, labels.link_issue, () => change("issue", "", recipient.value));
  const remove = button(controls, labels.menu_remove_password_protection, async () => {
    if (window.confirm(labels.confirm_remove_password_protection)) await change("remove", "", "");
  });
  const issued = element(modal, "div");
  function renderLink() {
    issued.replaceChildren();
    if (!model.token) return;
    const url = new URL(pagePath, location.origin);
    url.searchParams.set("token", model.token);
    const address = element(issued, "input");
    address.readOnly = true;
    address.value = url.href;
    address.className = "SiteBrushPasswordInput";
    button(issued, labels.files_copy_token_link, () => navigator.clipboard.writeText(address.value));
  }
  const listing = element(modal, "div");
  const date = seconds => seconds ? new Date(seconds * 1000).toLocaleString() : "—";
  function render() {
    issue.hidden = remove.hidden = !model.protected;
    listing.replaceChildren();
    for (const grant of model.links) {
      const row = element(listing, "section");
      const status = grant.Revoked ? labels.link_revoked : grant.Expires && grant.Expires * 1000 <= Date.now() ? labels.billing_backup_token_expired : labels.billing_backup_token_active;
      element(row, "strong", (grant.Name || grant.ID) + " · " + status);
      element(row, "p", labels.billing_backup_created_at + " " + date(grant.Created) + " · " + labels.files_expires + " " + (grant.Expires ? date(grant.Expires) : labels.link_forever));
      element(row, "p", labels.link_visits + " " + grant.Visits + " · " + labels.ax_requests + " " + grant.Requests + " · " + date(grant.First) + " — " + date(grant.Last));
      if (!grant.Revoked) {
        button(row, labels.link_revoke, () => change("revoke", grant.ID, grant.Name));
        button(row, labels.link_reissue, () => change("reissue", grant.ID, grant.Name));
      }
      const history = element(row, "div");
      button(row, labels.link_history, async () => {
        const records = await request("history", {id:grant.ID});
        history.replaceChildren();
        for (const record of records) element(history, "p", [date(record.At), record.Path, record.Address, record.Location, record.Agent].join(" · "));
      });
    }
  }
  async function refresh() {
    Object.assign(model, await request("list"));
    render();
  }
  button(modal, labels.tree_close, () => overlay.remove());
  render();
  refresh().catch(error => {alert.textContent = labels.tree_load_error + " " + error.message;});
}
