(function () {
  'use strict';
  const panel = document.querySelector('[data-control-diagnostics]');
  if (!panel) return;
  const banner = panel.querySelector('[data-control-banner]');
  const history = panel.querySelector('[data-control-history]');
  const activity = panel.querySelector('[data-control-activity]');
  const status = panel.querySelector('[data-control-status]');
  const incidents = panel.querySelector('[data-control-incidents]');
  const mailPanels = document.querySelectorAll('[data-mail-incidents]');
  const russian = document.documentElement.lang === 'ru';
  const model = { snapshot: null, socket: null, timer: null, stopped: false, pending: false, review: "", incidentKey: "" };

  function send(review) {
    if (model.pending || !model.socket || model.socket.readyState !== WebSocket.OPEN) return;
    model.pending = true;
    model.socket.send(JSON.stringify({ csrf: panel.dataset.csrf, review: review || '' }));
  }

  function sendReview() {
    if (!model.review || model.pending) return;
    if (!model.socket || model.socket.readyState !== WebSocket.OPEN) return;
    const review = model.review;
    model.review = '';
    send(review);
  }

  function renderProgress(progress) {
    activity.replaceChildren();
    if (!progress || !progress.operation) return;
    const caption = document.createElement('p');
    const label = russian ? 'Запись в БД' : 'Database write';
    caption.textContent = label + ' · ' + progress.operation + ' · ' + progress.phase;
    activity.append(caption);
    if (progress.total > 0) {
      const percent = Math.min(progress.phase === "complete" ? 100 : 99, Math.floor(100 * progress.done / progress.total));
      caption.textContent += ' · ' + percent + '% (' + progress.done + '/' + progress.total + ')';
      const progressBar = document.createElement('progress');
      progressBar.max = 100;
      progressBar.value = percent;
      progressBar.setAttribute('aria-label', label);
      activity.append(progressBar);
    }
    const lastProgress = Date.parse(progress.advanced);
    if (Number.isFinite(lastProgress) && lastProgress > 0) {
      const time = document.createElement('small');
      time.textContent = (russian ? 'Последний прогресс ' : 'Last progress ') + new Date(lastProgress).toLocaleTimeString();
      activity.append(time);
    }
  }

  function incidentRow(incident) {
    const row = document.createElement('li');
    const title = document.createElement('strong');
    let label = incident.event;
    if (russian && incident.event === 'gmail-delivery') label = incident.active ? 'Почта в Gmail не доставляется' : 'Доставка в Gmail восстановлена';
    if (russian && incident.event === 'smtp-spf') label = incident.active ? 'Проверка SPF выявила ошибку' : 'Настройка SPF проверена';
    if (incident.event === 'smtp-source') label = incident.code === 'spf'
      ? (russian ? 'Проверка SPF отправителя' : 'Sender SPF check')
      : (russian ? 'Проверка обратного DNS' : 'Reverse DNS check');
    if (incident.event === 'mail-recipient') label = russian ? 'Домен получателя' : 'Recipient domain';
    title.textContent = new Date(incident.lastSeen || incident.updated).toLocaleString() + ' · ' + label;
    const detail = document.createElement('p');
    detail.textContent = incident.detail + ' · ' + incident.id;
    row.append(title, detail);
    if (incident.count) {
      const summary = document.createElement('p');
      summary.textContent = (incident.event === 'smtp-spf' ? (russian ? 'Проверок ' : 'Checks ') : (russian ? 'Срабатываний ' : 'Occurrences ')) + incident.count +
        ' · ' + (russian ? 'Впервые ' : 'First seen ') + new Date(incident.firstSeen).toLocaleString();
      row.append(summary);
      const days = document.createElement('details');
      const heading = document.createElement('summary');
      heading.textContent = russian ? 'По дням · время сервера' : 'By day · server time';
      days.append(heading);
      const byDay = document.createElement('ul');
      (incident.days || []).slice().reverse().forEach(function appendDay(day) {
        const entry = document.createElement('li');
        entry.textContent = day.date + ' · ' + day.count;
        byDay.append(entry);
      });
      days.append(byDay);
      row.append(days);
    }
    if (incident.active) renderIncidentHelp(row, incident);
    if (incident.reviewedBy) {
      const review = document.createElement('small');
      review.textContent = (russian ? 'Просмотрено ' : 'Reviewed ') + incident.reviewedBy + ' · ' + new Date(incident.reviewedAt).toLocaleString();
      row.append(review);
    } else {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'btn btn-outline-secondary btn-sm';
      button.textContent = russian ? 'Отметить просмотренной' : 'Mark reviewed';
      button.addEventListener('click', function reviewIncident() {
        model.review = incident.id;
        sendReview();
      });
      row.append(button);
    }
    return row;
  }

  function renderIncidentHelp(row, incident) {
    const hint = document.createElement('p');
    if (incident.event === 'smtp-source') {
      hint.textContent = incident.code === 'spf'
        ? (russian ? 'SiteBrush остановил отправку до подключения. Проверьте SPF для исходящего IP.' : 'SiteBrush stopped before connecting. Check SPF for the outbound IP.')
        : (russian ? 'SiteBrush остановил отправку до подключения. Настройте PTR у провайдера IP и запись A/AAAA для имени из PTR. Проверьте с сервера командой dig -x ' : 'SiteBrush stopped before connecting. Configure PTR at the IP provider and A/AAAA for its hostname. Check from the server with dig -x ') + incident.source;
      if (incident.code !== 'spf') hint.textContent += russian ? ' и сверьте адреса командами dig ИМЯ A и dig ИМЯ AAAA.' : ' and check the addresses using dig HOST A and dig HOST AAAA.';
    } else if (incident.event === 'mail-recipient') {
      hint.textContent = russian ? 'Проверьте адрес получателя и MX или A/AAAA его домена. Для предупреждений о диске проверьте email владельца установки.' : 'Check the recipient address and its MX or A/AAAA records. For disk alerts, check the installation owner’s email.';
    } else if (incident.event === 'smtp-spf') {
      hint.textContent = incident.spfNeedsMerge
        ? (russian ? 'Объедините запись ниже с правилами других отправителей. В DNS должна остаться одна запись SPF.' : 'Merge this record with rules for other senders. Publish one SPF record.')
        : (russian ? 'Обновите единственную запись SPF у DNS-провайдера.' : 'Update the single SPF record at your DNS provider.');
    }
    if (incident.event === 'gmail-delivery') hint.textContent = mailDeliveryHelp(incident.detail, russian);
    if (hint.textContent) row.append(hint);
    if (!incident.spf) return;
    const label = document.createElement('label');
    label.textContent = 'TXT · ' + incident.domain + ' (@)';
    const record = document.createElement('textarea');
    record.className = 'form-control';
    record.readOnly = true;
    record.rows = 2;
    record.value = incident.spf;
    label.append(record);
    const copy = document.createElement('button');
    copy.type = 'button';
    copy.className = 'btn btn-outline-secondary btn-sm';
    copy.textContent = russian ? 'Копировать SPF' : 'Copy SPF';
    copy.addEventListener('click', async function copySPF() {
      try {
        await navigator.clipboard.writeText(incident.spf);
        copy.textContent = russian ? 'Скопировано' : 'Copied';
      } catch {
        record.focus();
        record.select();
      }
    });
    row.append(label, copy);
  }

  function render() {
    const snapshot = model.snapshot;
    status.textContent = snapshot.error || '';
    if (snapshot.error && !snapshot.incidents) return;
    renderProgress(snapshot.progress);
    const entries = snapshot.incidents || [];
    const incidentKey = JSON.stringify(entries);
    if (model.incidentKey === incidentKey) return;
    model.incidentKey = incidentKey;
    const critical = entries.filter(function needsAttention(incident) { return incident.active || !incident.reviewedBy; });
    const reviewed = entries.filter(function wasReviewed(incident) { return !incident.active && incident.reviewedBy; });
    banner.hidden = critical.length === 0;
    incidents.replaceChildren(...critical.map(incidentRow));
    history.hidden = reviewed.length === 0;
    history.querySelector('ul').replaceChildren(...reviewed.map(incidentRow));
    const mailEntries = critical.filter(function isMailIncident(incident) {
      return incident.event === 'smtp-spf' || incident.event === 'smtp-source' || incident.event === 'gmail-delivery' || incident.event === 'mail-recipient';
    });
    mailPanels.forEach(function renderMailIncidents(mailPanel) {
      mailPanel.hidden = mailEntries.length === 0;
      mailPanel.querySelector('ul').replaceChildren(...mailEntries.map(incidentRow));
    });
  }

  function schedule() {
    if (!model.stopped) model.timer = window.setTimeout(connectOrRead, 2000);
  }

  function connectOrRead() {
    if (model.stopped) return;
    if (model.socket) {
      send('');
      schedule();
      return;
    }
    const endpoint = new URL('/?server_control_diagnostics_ws', location.href);
    endpoint.protocol = endpoint.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = new WebSocket(endpoint);
    model.socket = socket;
    socket.onopen = function connected() { send(''); schedule(); };
    socket.onmessage = function received(message) {
      model.pending = false;
      try {
        model.snapshot = JSON.parse(message.data);
        render();
        sendReview();
      } catch {
        status.textContent = russian ? 'Ошибка чтения диагностики' : 'Diagnostics response could not be read';
      }
    };
    socket.onclose = function disconnected() {
      window.clearTimeout(model.timer);
      model.socket = null;
      model.pending = false;
      if (!model.stopped) {
        status.textContent = russian ? 'Связь с диагностикой прервана' : 'Diagnostics disconnected';
        schedule();
      }
    };
  }

  window.addEventListener('pagehide', function stopDiagnostics() {
    model.stopped = true;
    window.clearTimeout(model.timer);
    if (model.socket) model.socket.close();
  });
  connectOrRead();
})();
