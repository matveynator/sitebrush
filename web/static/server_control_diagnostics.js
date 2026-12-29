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
  const smtpPanel = document.querySelector('[data-smtp-egress]');
  const russian = document.documentElement.lang === 'ru';
  const model = { snapshot: null, socket: null, timer: null, stopped: false, pending: false, commands: [], incidentKey: "" };

  function send() {
    if (model.pending || !model.socket || model.socket.readyState !== WebSocket.OPEN) return;
    const command = model.commands[0];
    try {
      model.socket.send(JSON.stringify({ csrf: panel.dataset.csrf, ...command }));
      model.pending = true;
      if (command) model.commands.shift();
    } catch {
      status.textContent = russian ? 'Команду диагностики не удалось отправить' : 'Diagnostics command could not be sent';
    }
  }

  function submit(command) {
    model.commands.push(command);
    send();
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
    if (incident.event === 'smtp-spf') {
      label = russian ? 'Настройка DNS для почты не завершена' : 'Mail DNS setup is incomplete';
      if (incident.deferred) label = russian ? 'Проверка DNS отложена' : 'DNS check deferred';
      else if (!incident.active) label = russian ? 'Почтовый DNS настроен' : 'Mail DNS is ready';
      row.className = 'alert alert-' + (incident.deferred ? 'secondary' : incident.active ? 'warning' : 'success');
    }
    if (incident.event === 'smtp-source') label = russian ? 'Проверка SPF отправителя' : 'Sender SPF check';
    if (incident.event === 'mail-recipient') label = russian ? 'Домен получателя' : 'Recipient domain';
    title.textContent = new Date(incident.event === 'smtp-spf' ? incident.updated : incident.lastSeen || incident.updated).toLocaleString() + ' · ' + label;
    const detail = document.createElement('p');
    detail.textContent = incident.detail + ' · ' + incident.id;
    row.append(title, detail);
    if (incident.deferred && incident.lastReliable) {
      const last = document.createElement('p');
      last.textContent = (russian ? 'Последний результат DNS · ' : 'Last DNS result · ') + new Date(incident.lastReliable).toLocaleString();
      row.append(last);
    }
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
    if (incident.event === 'smtp-spf' && !incident.deferred) {
      const completed = (incident.mailIPs || []).filter(address => !(incident.ptrIssues || []).some(issue => issue.startsWith(address + ' '))).map(address => 'PTR ↔ A/AAAA · ' + address);
      if (incident.spfReady) completed.unshift('SPF');
      completed.forEach(check => {
        const line = document.createElement('p');
        line.className = 'text-success';
        line.textContent = '✓ ' + check;
        row.append(line);
      });
    }
    if (incident.active && !incident.deferred && !incident.closedAt) renderIncidentHelp(row, incident);
    if (incident.reviewedBy) {
      const review = document.createElement('small');
      review.textContent = (russian ? 'Просмотрено ' : 'Reviewed ') + incident.reviewedBy + ' · ' + new Date(incident.reviewedAt).toLocaleString();
      row.append(review);
    }
    if (incident.closedAt) {
      const closure = document.createElement('p');
      closure.textContent = (russian ? 'Закрыто ' : 'Closed by ') + incident.closedBy + ' · ' + new Date(incident.closedAt).toLocaleString();
      row.append(closure);
      return row;
    }
    const actions = document.createElement('div');
    actions.className = 'd-flex flex-wrap gap-2';
    if (!incident.reviewedBy) {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'btn btn-outline-secondary btn-sm';
      button.textContent = russian ? 'Отметить просмотренной' : 'Mark reviewed';
      button.addEventListener('click', function reviewIncident() {
        submit({ review: incident.id });
      });
      actions.append(button);
    }
    const closeButton = document.createElement('button');
    closeButton.type = 'button';
    closeButton.className = 'btn btn-outline-secondary btn-sm';
    closeButton.textContent = russian ? 'Закрыть инцидент' : 'Close incident';
    closeButton.addEventListener('click', function closeIncident() {
      submit({ close: { id: incident.id, updated: incident.updated } });
    });
    actions.append(closeButton);
    row.append(actions);
    return row;
  }

  function renderIncidentHelp(row, incident) {
    const hint = document.createElement('p');
    if (incident.event === 'smtp-source') {
      hint.textContent = russian ? 'SiteBrush остановил отправку до подключения. Проверьте SPF для исходящего IP.' : 'SiteBrush stopped before connecting. Check SPF for the outbound IP.';
    } else if (incident.event === 'mail-recipient') {
      hint.textContent = incident.detail.endsWith(' · Recipient domain is invalid or reserved')
        ? (russian ? 'Адрес получателя отклонён до подключения к почтовому серверу. Проверьте email в почтовом журнале.' : 'The recipient address was rejected before connecting to a mail server. Check the email in the mail journal.')
        : (russian ? 'Проверьте адрес получателя и MX или A/AAAA его домена. Для предупреждений о диске проверьте email владельца установки.' : 'Check the recipient address and its MX or A/AAAA records. For disk alerts, check the installation owner’s email.');
    } else if (incident.event === 'smtp-spf' && !incident.spfReady) {
      hint.textContent = incident.spfNeedsMerge
        ? (russian ? 'Объедините запись ниже с правилами других отправителей. В DNS должна остаться одна запись SPF.' : 'Merge this record with rules for other senders. Publish one SPF record.')
        : (russian ? 'Обновите единственную запись SPF у DNS-провайдера.' : 'Update the single SPF record at your DNS provider.');
    }
    if (incident.event === 'gmail-delivery') hint.textContent = mailDeliveryHelp(incident.detail, russian);
    if (hint.textContent) row.append(hint);
    if (incident.event !== 'smtp-spf') return;
    const addresses = (incident.mailIPs || []).filter(address => (incident.ptrIssues || []).some(issue => issue.startsWith(address + ' ')));
    if (addresses.length) {
      const ptrHelp = document.createElement('p');
      ptrHelp.textContent = russian ? 'У провайдера IP задайте PTR для каждого адреса на главное имя сервера.' : 'At your IP provider, set the PTR of each address to the main server hostname.';
      const ptrRecords = document.createElement('pre');
      ptrRecords.textContent = addresses.map(address => address + ' → ' + incident.domain + '.').join('\n');
      const forwardHelp = document.createElement('p');
      forwardHelp.textContent = russian ? 'В DNS-зоне этого имени должны быть соответствующие A и AAAA. Сохраните остальные записи зоны.' : 'The DNS zone for this hostname needs the corresponding A and AAAA records. Keep the rest of the zone records.';
      const forwardRecords = document.createElement('pre');
      forwardRecords.textContent = addresses.map(address => '@ IN ' + (address.includes(':') ? 'AAAA ' : 'A ') + address).join('\n');
      row.append(ptrHelp, ptrRecords, forwardHelp, forwardRecords);
    }
    if (incident.ptrIssues && incident.ptrIssues.length) {
      const observed = document.createElement('details');
      const heading = document.createElement('summary');
      heading.textContent = russian ? 'Что вернул DNS с этого сервера' : 'DNS results from this server';
      const issues = document.createElement('pre');
      issues.textContent = incident.ptrIssues.join('\n');
      observed.append(heading, issues);
      row.append(observed);
    }
    if (!incident.spf || incident.spfReady) return;
    // TXT character strings are concatenated by the resolver without any separator.
    const quotedSPF = (incident.spf.match(/.{1,255}/g) || []).map(part => JSON.stringify(part)).join(' ');
    const label = document.createElement('label');
    label.textContent = (incident.spfNeedsMerge ? (russian ? 'Черновик для объединения' : 'Draft for merging') : 'TXT') + ' · ' + incident.domain;
    const record = document.createElement('textarea');
    record.className = 'form-control';
    record.readOnly = true;
    record.rows = 2;
    record.value = '@ IN TXT ' + quotedSPF;
    label.append(record);
    const copy = document.createElement('button');
    copy.type = 'button';
    copy.className = 'btn btn-outline-secondary btn-sm';
    copy.textContent = russian ? 'Копировать строку TXT' : 'Copy TXT record';
    copy.addEventListener('click', async function copySPF() {
      try {
        await navigator.clipboard.writeText(record.value);
        copy.textContent = russian ? 'Скопировано' : 'Copied';
      } catch {
        record.focus();
        record.select();
      }
    });
    const legacy = document.createElement('details');
    const legacyHeading = document.createElement('summary');
    legacyHeading.textContent = russian ? 'Устаревший формат SPF, для справки' : 'Legacy SPF format, for reference';
    const legacyRecord = document.createElement('pre');
    legacyRecord.textContent = '@ IN SPF ' + quotedSPF;
    legacy.append(legacyHeading, legacyRecord);
    row.append(label, copy, legacy);
  }

  function renderSMTP(snapshot) {
    if (!smtpPanel || !snapshot) return;
    smtpPanel.hidden = false;
    const button = smtpPanel.querySelector('[data-smtp-test]');
    const smtpStatus = smtpPanel.querySelector('[data-smtp-status]');
    const endpointList = smtpPanel.querySelector('[data-smtp-endpoints]');
    button.disabled = snapshot.running;
    if (snapshot.running) {
      smtpStatus.textContent = russian ? 'Проверяем исходящие подключения…' : 'Checking outbound connections…';
      return;
    }
    const report = snapshot.report;
    if (!report) return;
    const summaries = {
      reachable: russian ? 'Исходящий TCP/25 доступен.' : 'Outbound TCP/25 is reachable.',
      likely_blocked: russian ? 'Исходящий TCP/25 недоступен. Вероятная блокировка. Проверьте ограничения у провайдера.' : 'Outbound TCP/25 is unavailable and likely blocked. Check your provider’s restrictions.',
      source_unavailable: russian ? 'Исходящий IP-адрес недоступен.' : 'The outbound IP address is unavailable.',
      inconclusive: russian ? 'Данных недостаточно для вывода о блокировке TCP/25.' : 'The results are inconclusive for TCP/25 blocking.'
    };
    const owner = snapshot.owner;
    smtpStatus.textContent = [summaries[report.state], report.source, owner.name, new Date(report.checkedAt).toLocaleString()].filter(Boolean).join(' · ');
    if (owner.support) {
      const support = document.createElement('a');
      support.href = owner.support;
      support.textContent = russian ? 'Поддержка' : 'Support';
      smtpStatus.append(' · ', support);
    }
    if (owner.name === 'Hetzner Online GmbH') {
      const hetznerPanels = [['Robot', 'https://robot.hetzner.com/'], ['Cloud Console', 'https://console.hetzner.cloud/']];
      hetznerPanels.forEach(function addProviderPanel([name, url]) {
        const providerPanel = document.createElement('a');
        providerPanel.href = url;
        providerPanel.textContent = name;
        smtpStatus.append(' · ', providerPanel);
      });
    }
    const endpoints = [...(report.mx || []), report.internet, ...(report.submission || [])];
    endpointList.replaceChildren(...endpoints.filter(endpoint => endpoint.port).map(function renderEndpoint(endpoint) {
      const row = document.createElement('li');
      const outcome = endpoint.reached ? (russian ? 'TCP доступен' : 'TCP reachable') : endpoint.failure;
      row.textContent = [endpoint.domain, endpoint.host !== endpoint.domain ? endpoint.host : '', 'TCP/' + endpoint.port, outcome].filter(Boolean).join(' · ');
      return row;
    }));
  }

  function render() {
    const snapshot = model.snapshot;
    status.textContent = snapshot.error || '';
    if (snapshot.error && !snapshot.incidents) return;
    renderProgress(snapshot.progress);
    renderSMTP(snapshot.smtp);
    const entries = snapshot.incidents || [];
    const incidentKey = JSON.stringify(entries);
    if (model.incidentKey === incidentKey) return;
    model.incidentKey = incidentKey;
    function mailDNSConfiguration(incident) {
      return incident.event === 'smtp-spf' || (incident.event === 'smtp-source' && incident.code === 'rdns');
    }
    const critical = entries.filter(function needsAttention(incident) { return !incident.closedAt && !mailDNSConfiguration(incident) && (incident.active || !incident.reviewedBy); });
    const reviewed = entries.filter(function isHistory(incident) { return (incident.closedAt && incident.closedBy !== 'SiteBrush') || (!mailDNSConfiguration(incident) && !incident.active && incident.reviewedBy); });
    banner.hidden = critical.length === 0;
    incidents.replaceChildren(...critical.map(incidentRow));
    history.hidden = reviewed.length === 0;
    history.querySelector('ul').replaceChildren(...reviewed.map(incidentRow));
    const mailEntries = [
      ...entries.filter(function incompleteMailDNS(incident) { return incident.event === 'smtp-spf' && (!incident.closedAt || incident.closedBy === 'SiteBrush'); }),
      ...critical.filter(function isMailIncident(incident) { return incident.event === 'smtp-source' || incident.event === 'gmail-delivery' || incident.event === 'mail-recipient'; })
    ];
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
      send();
      schedule();
      return;
    }
    const endpoint = new URL('/?server_control_diagnostics_ws', location.href);
    endpoint.protocol = endpoint.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = new WebSocket(endpoint);
    model.socket = socket;
    socket.onopen = function connected() { send(); schedule(); };
    socket.onmessage = function received(message) {
      model.pending = false;
      try {
        model.snapshot = JSON.parse(message.data);
        render();
        if (model.commands.length) send();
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
  smtpPanel?.querySelector('[data-smtp-test]')?.addEventListener('click', function runSMTPCheck() {
    submit({ smtp: true });
  });
  connectOrRead();
})();
