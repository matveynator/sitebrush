function mailDeliveryHelp(diagnosis, russian) {
  const reason = String(diagnosis || '').toLowerCase();
  if (!reason) return '';
  const instructions = [
    [/reverse dns|ptr record|4\.7\.23|5\.7\.25/, 'Проверьте PTR исходящего IP у провайдера и совпадение с A/AAAA имени из PTR.', 'Check the outbound IP’s PTR at the provider and its matching A/AAAA record.'],
    [/not authorized by spf|spf validation|spf record|[45]\.7\.27/, 'Проверьте SPF домена отправителя и добавьте фактический исходящий IP.', 'Review the sender domain’s SPF and authorize the actual outbound IP.'],
    [/sender unauthenticated|[45]\.7\.26/, 'Проверьте SPF, подпись DKIM и соответствие домена From политике DMARC.', 'Check SPF, DKIM signing and alignment with the From domain’s DMARC policy.'],
    [/disallowed for direct sending/, 'Проверьте, разрешена ли прямая отправка с этого IP. Используйте разрешённый IP или настроенный релей.', 'Check whether direct sending is allowed for this IP. Use an authorized IP or a configured relay.'],
    [/reputation|rate limit|sending limit/, 'Проверьте репутацию домена и IP в Google Postmaster Tools и снизьте темп отправки.', 'Check domain and IP reputation in Google Postmaster Tools and reduce the sending rate.'],
    [/user unknown|5\.1\.1/, 'Проверьте написание адреса и существует ли ящик у получателя.', 'Verify the address and whether the recipient mailbox exists.'],
    [/mailbox full|[45]\.2\.2/, 'Попросите получателя освободить место в почтовом ящике.', 'Ask the recipient to free space in their mailbox.'],
    [/does not accept mail|no mail route|domain is invalid/, 'Исправьте адрес получателя. Если домен ваш, проверьте его MX и A/AAAA.', 'Correct the recipient address. If you manage the domain, check its MX and A/AAAA records.'],
    [/dns lookup/, 'Проверьте DNS с отправляющего сервера. При временном сбое повторите после восстановления DNS.', 'Check DNS from the sending server and retry after DNS recovers.'],
    [/refused the connection/, 'Проверьте, слушает ли почтовый сервер получателя указанный SMTP-порт.', 'Check whether the recipient mail server listens on the listed SMTP port.'],
    [/tls|starttls/, 'Проверьте STARTTLS, сертификат и имя сервера в маршруте доставки.', 'Check STARTTLS, the certificate and the route hostname.'],
    [/connection|timed out/, 'Проверьте маршрут и доступность исходящего SMTP-порта с отправляющего сервера.', 'Check routing and outbound SMTP reachability from the sending server.'],
    [/relay denied|relay refused|authentication failed/, 'Проверьте настройки и право отправки через выбранный релей.', 'Check relay settings and its sending authorization.'],
    [/5\.7\.1|smtp sender rejected|message rejected/, 'Точная причина отказа не указана. Сверьте исходящий IP, PTR, SPF, DKIM и DMARC с настройками отправки.', 'The exact rejection reason is unknown. Verify the outbound IP, PTR, SPF, DKIM and DMARC.']
  ];
  for (const [pattern, russianText, englishText] of instructions) {
    if (pattern.test(reason)) return russian ? russianText : englishText;
  }
  return russian ? 'Проверьте указанную стадию SMTP, маршрут и состояние почтового сервера.' : 'Check the reported SMTP stage, route and mail server status.';
}

(function startMailJournal() {
  'use strict';
  const settingsElement = document.querySelector('[data-mail-settings]');
  const labelsElement = document.getElementById('mail-journal-labels');
  if (!settingsElement || !labelsElement) return;
  const journalModel = { labels: {}, snapshot: null, feedback: '', connection: null, retryTimer: null, expanded: new Set(), initialPositionRestored: false };
  try { journalModel.labels = JSON.parse(labelsElement.textContent); }
  catch (parseError) { document.querySelector('[data-mail-feedback]').textContent = String(parseError); return; }
  const dateFormatter = new Intl.DateTimeFormat(settingsElement.dataset.language || navigator.language, { dateStyle: 'long', timeStyle: 'long' });
  const securityView = settingsElement.dataset.mode === 'security';
  const counterDialog = document.querySelector('[data-mail-counter-dialog]');
  journalModel.counter = null;
  journalModel.counterSequence = 0;

  function label(labelName, fallback) { return journalModel.labels[labelName] || fallback || labelName; }
  function normalizeSnapshot(snapshot) {
    // Journal operations use Go field names; their embedded events use explicit JSON names.
    (snapshot.Servers || []).forEach(function normalizeServer(server) {
      (server.MailOperations || []).forEach(function normalizeOperation(operation) {
        operation.OriginInstallationID = String(operation.OriginInstallationID || '');
        const receivedSteps = Array.isArray(operation.Steps) ? operation.Steps : [];
        operation.Steps = receivedSteps.filter(function validStep(step) { return step !== null && typeof step === 'object' && !Array.isArray(step); }).map(function normalizeStep(step) {
          return {
            Stage: String(step.stage || step.Stage || ''),
            AcceptedBy: String(step.accepted_by || step.AcceptedBy || ''),
            CreatedAt: String(step.created_at || step.CreatedAt || ''),
            Transport: String(step.transport || step.Transport || ''),
            Route: String(step.route || step.Route || ''),
            Attempt: step.attempt || step.Attempt || 0,
            SMTPCode: String(step.smtp_code || step.SMTPCode || ''),
            Detail: String(step.detail || step.Detail || '')
          };
        });
      });
    });
    return snapshot;
  }
  function readableTime(timestamp) {
    const parsedDate = new Date(String(timestamp).replace(/(\.\d{3})\d+(Z|[+-])/, '$1$2'));
    return Number.isNaN(parsedDate.getTime()) ? label('mail_journal_unknown') : dateFormatter.format(parsedDate);
  }
  function element(tagName, textContent, className) {
    const createdElement = document.createElement(tagName);
    if (textContent !== undefined) createdElement.textContent = textContent;
    if (className) createdElement.className = className;
    return createdElement;
  }
  function showFeedback() {
    document.querySelectorAll('[data-mail-feedback]').forEach(function updateFeedback(feedbackElement) { feedbackElement.textContent = journalModel.feedback; });
  }
  function sendCommand(command) {
    if (!journalModel.connection || journalModel.connection.readyState !== WebSocket.OPEN) {
      journalModel.feedback = label('mail_journal_disconnected'); showFeedback(); return;
    }
    command.CSRF = settingsElement.dataset.csrf;
    journalModel.feedback = label('mail_journal_working'); showFeedback();
    journalModel.connection.send(JSON.stringify(command));
  }
  function actionButton(buttonLabel, command) {
    const buttonElement = element('button', buttonLabel, 'btn btn-outline-secondary btn-sm me-2');
    buttonElement.type = 'button';
    buttonElement.addEventListener('click', function submitJournalAction() { sendCommand(command); });
    return buttonElement;
  }
  function visibleBlocks() {
    const accountBlocks = (journalModel.snapshot.AccountBlocks || []).map(function accountBlock(entry) { return {IP: entry.IP, Reason: entry.Reason, ExpiresAt: entry.Until, Scope: 'installation', OriginInstallationID: journalModel.snapshot.LocalInstallationID, Source: 'account_mail'}; });
    return [...(journalModel.snapshot.Blocks || []), ...accountBlocks];
  }
  function blockFor(originID, address) {
    return visibleBlocks().find(function matchesBlock(block) { return block.IP === address && (block.Scope === 'global' || block.OriginInstallationID === originID); });
  }
  function addressDescription(address) {
    if (!address) return label('mail_journal_unknown');
    const geography = ((journalModel.snapshot && journalModel.snapshot.IPDetails) || {})[address];
    return address + ' · ' + (geography && geography.Location ? geography.Location : label('mail_journal_geography_unknown'));
  }
  function blockButton(originID, address, operationID) {
    const blockedEntry = blockFor(originID, address);
    const geography = ((journalModel.snapshot && journalModel.snapshot.IPDetails) || {})[address];
    if (!securityView || (!blockedEntry && (!geography || !geography.CanBlock))) return null;
    const buttonElement = actionButton(label(blockedEntry ? 'mail_journal_unblock' : 'mail_journal_block'), { Action: blockedEntry ? 'unblock' : 'block', OperationID: operationID || '', OriginInstallationID: originID, IP: address, Source: blockedEntry ? blockedEntry.Source || '' : '' });
    if (blockedEntry && !journalModel.snapshot.Central && blockedEntry.Scope !== 'installation') { buttonElement.disabled = true; buttonElement.textContent = label('mail_journal_central_managed'); }
    return buttonElement;
  }
  function humanTransport(report) {
    return String(report || '').split('; ').map(function describeConnection(connectionReport) {
      const fields = new Map();
      connectionReport.split(/\s+/).forEach(function parseField(transportField) {
        const separator = transportField.indexOf('=');
        if (separator > 0) fields.set(transportField.slice(0, separator), transportField.slice(separator + 1));
      });
      if ((fields.get('transport') || '').startsWith('netchan')) return 'NetChan ' + (fields.get('netchan_sender') || '') + ' / ' + (fields.get('protocol') || '').toUpperCase() + ' / ' + (fields.get('network') || '').toUpperCase() + (fields.get('destination') ? ' → ' + fields.get('destination') : '');
      if (fields.get('transport') === 'smtp') {
        return ['SMTP', fields.get('source') ? label('mail_journal_source', 'Outgoing IP') + ': ' + fields.get('source') : '',
          fields.get('mx'), fields.get('destination'), fields.get('protocol') === 'starttls' ? 'STARTTLS' : fields.get('protocol')].filter(Boolean).join(' · ');
      }
      if (['http', 'https'].includes(fields.get('transport'))) return [fields.get('transport').toUpperCase(), fields.get('host'), fields.get('destination'), fields.get('protocol')].filter(Boolean).join(' · ');
      return '';
    }).filter(Boolean).join(' → ');
  }
  function deliveryDiagnostic(detail) {
    try {
      const diagnostic = JSON.parse(detail);
      return diagnostic && typeof diagnostic === 'object' && !Array.isArray(diagnostic) ? diagnostic : {};
    } catch (parseError) {
      return {};
    }
  }
  function smtpStage(stage) {
    const names = {connect: 'Connect', greeting: 'Greeting', starttls: 'STARTTLS', auth: 'AUTH', mail_from: 'MAIL FROM', rcpt_to: 'RCPT TO', data: 'DATA', acceptance: 'Final acceptance'};
    return Object.hasOwn(names, stage) ? label('mail_journal_smtp_' + stage, names[stage]) : '';
  }
  function deliveryRoute(step, diagnostic) {
    const connection = humanTransport(step.Transport);
    if (connection) return connection;
    if (diagnostic.smtp_server) return 'SMTP · ' + diagnostic.smtp_server;
    if (step.Route === 'relay') return label('mail_journal_relay', 'Via mail relay');
    if (step.Route === 'submission') return 'SMTP relay';
    if (step.Route === 'local') return label('mail_journal_direct', 'Direct SMTP');
    return '';
  }
  function stepLabel(step) {
    if (step.Stage === 'accepted' && step.AcceptedBy === 'central_relay') return label('mail_monitor_stage_relay_accepted');
    if (step.Stage === 'accepted' && step.AcceptedBy === 'smtp_relay') return label('mail_monitor_stage_smtp_relay_accepted', 'Accepted by SMTP relay');
    if (step.Stage === 'failed' && deliveryDiagnostic(step.Detail).failure === 'Email code expired') return label('mail_monitor_stage_code_expired', 'Email code expired');
    if (step.Stage === 'attempt_failed') return label('mail_monitor_stage_attempt_failed', 'Delivery attempt failed');
    return label('mail_monitor_stage_' + step.Stage);
  }
  function stageTone(stage, acceptedBy) {
    if (['failed', 'retry', 'registration_rejected', 'mail_blocked'].includes(stage) || String(stage || '').endsWith('_failed')) return 'error';
    if ((stage === 'accepted' && acceptedBy !== 'central_relay') || ['registration_complete', 'recovery_complete', 'registration_verified', 'mail_unblocked'].includes(stage)) return 'success';
    return 'pending';
  }
  function smtpOutcome(step, diagnostic) {
    return [smtpStage(diagnostic.smtp_stage), step.SMTPCode ? 'SMTP ' + step.SMTPCode : '', diagnostic.smtp_reply || diagnostic.failure].filter(Boolean).join(' · ');
  }
  function operationFacts(operation, deliveryStep) {
    const unknown = label('mail_journal_unknown');
    const messageKind = operation.MessageKind || operation.Kind;
    return [
      [label('mail_journal_sender', 'From'), operation.Sender || unknown],
      [label('mail_monitor_recipient', 'Recipient'), operation.Recipient || unknown],
      [label('mail_monitor_kind', 'Type'), messageKind ? label('mail_monitor_kind_' + messageKind, messageKind) : unknown],
      [label('mail_journal_site', 'Site'), operation.Domain || unknown],
      [label('mail_journal_route', 'Delivery route'), deliveryStep ? deliveryRoute(deliveryStep, deliveryDiagnostic(deliveryStep.Detail)) || unknown : unknown],
      [label('mail_journal_initiator'), addressDescription(operation.InitiatorIP)],
      [label('mail_journal_installation'), [
        operation.OriginInstallationID, operation.InstallationIP ? addressDescription(operation.InstallationIP) + ' (' + label('mail_journal_reported_ip') + ')' : ''
      ].filter(Boolean).join(' · ') || unknown]
    ];
  }
  function stepLines(step, sender) {
    const diagnostic = deliveryDiagnostic(step.Detail);
    const route = deliveryRoute(step, diagnostic);
    const outcome = smtpOutcome(step, diagnostic);
    return [
      route,
      diagnostic.sender && diagnostic.sender !== sender ? label('mail_journal_sender', 'From') + ': ' + diagnostic.sender : '',
      step.Attempt ? label('mail_monitor_attempt_label') + ' ' + step.Attempt : '',
      outcome
    ].filter(Boolean);
  }
  function deliveryLog(operation, status, facts, steps, reason) {
    const lines = [
      label('mail_journal_log_title', 'SiteBrush mail delivery log'),
      label('mail_monitor_state', 'Status') + ': ' + status,
      ...facts.map(function factLine(fact) { return fact[0] + ': ' + fact[1]; })
    ];
    if (reason) lines.push(label('mail_journal_reason', 'Failure reason') + ': ' + reason);
    if (operation.ID) lines.push('Journal ID: ' + operation.ID);
    if (operation.UpdatedAt) lines.push(label('mail_journal_updated', 'Updated') + ': ' + operation.UpdatedAt);
    lines.push('', label('mail_journal_steps'));
    steps.forEach(function logStep(step) {
      lines.push([step.CreatedAt || label('mail_journal_unknown'), stepLabel(step), ...stepLines(step, operation.Sender)].join(' · '));
    });
    return lines.join('\n');
  }
  function copyButton(operation, status, facts, steps, reason) {
    const buttonElement = element('button', label('mail_journal_copy', 'Copy full mail log'), 'btn btn-sm mail-journal-copy');
    buttonElement.type = 'button';
    const feedback = element('small', '', 'mail-journal-copy-feedback');
    feedback.setAttribute('role', 'status');
    buttonElement.addEventListener('click', async function copyDeliveryLog() {
      const copiedText = deliveryLog(operation, status, facts, steps, reason);
      try {
        await navigator.clipboard.writeText(copiedText);
        feedback.textContent = label('mail_journal_copied', 'Mail log copied');
      } catch {
        const dialog = document.querySelector('[data-mail-copy-dialog]');
        if (!dialog) return;
        const copyText = dialog.querySelector('textarea');
        copyText.value = copiedText;
        dialog.showModal();
        copyText.focus();
        copyText.select();
      }
    });
    const controls = element('div', undefined, 'mail-journal-copy-controls');
    controls.append(buttonElement, feedback);
    return controls;
  }
  function renderOperation(operation, inspection) {
    const steps = [...operation.Steps].sort(function compareSteps(firstStep, secondStep) { return (firstStep.CreatedAt || '\uffff').localeCompare(secondStep.CreatedAt || '\uffff'); });
    const statusStep = steps.findLast(function sameStatus(step) {
      const relayAcceptance = step.Stage === 'accepted' && step.AcceptedBy === 'central_relay';
      return relayAcceptance ? operation.Stage === 'relay_accepted' : step.Stage === operation.Stage;
    });
    const status = statusStep ? stepLabel(statusStep) : label('mail_monitor_stage_' + operation.Stage);
    const tone = stageTone(operation.Stage, statusStep && statusStep.AcceptedBy);
    const operationElement = element('article', undefined, 'expense-mail-monitor-event mail-journal-card');
    operationElement.dataset.tone = tone;
    const heading = element('div', undefined, 'mail-journal-card-heading');
    heading.append(element('strong', status, 'mail-journal-status'), element('small', readableTime(operation.UpdatedAt), 'mail-journal-time'));
    operationElement.append(heading);
    function hasConnection(step) { return Boolean(step.Transport || deliveryDiagnostic(step.Detail).smtp_server); }
    const deliveryStep = statusStep && hasConnection(statusStep)
      ? statusStep
      : steps.findLast(hasConnection) || steps.findLast(function hasRoute(step) { return Boolean(step.Route); });
    const facts = operationFacts(operation, deliveryStep);
    const factsElement = element('dl', undefined, 'mail-journal-facts');
    facts.forEach(function renderFact(fact) {
      const entry = element('div');
      entry.append(element('dt', fact[0]), element('dd', fact[1]));
      factsElement.append(entry);
    });
    operationElement.append(factsElement);
    const failedStep = steps.findLast(function wasFailure(step) { return stageTone(step.Stage, step.AcceptedBy) === 'error'; });
    const reason = failedStep ? smtpOutcome(failedStep, deliveryDiagnostic(failedStep.Detail)) : '';
    if (tone === 'error' || failedStep) {
      const errorElement = element('div', undefined, 'mail-journal-error');
      const reasonLabel = tone === 'error' ? label('mail_journal_reason', 'Failure reason') : label('mail_journal_previous_failure', 'Previous failed attempt');
      errorElement.append(element('p', reason ? reasonLabel + ': ' + reason : reasonLabel));
      const guidance = mailDeliveryHelp(reason, settingsElement.dataset.language === 'ru');
      if (guidance) errorElement.append(element('p', guidance));
      errorElement.append(copyButton(operation, status, facts, steps, reason));
      operationElement.append(errorElement);
    }
    const detailsElement = element('details', undefined, 'mail-journal-details');
    const expandedID = inspection ? operation.ID + '/' + operation.MessageID : operation.ID;
    detailsElement.open = journalModel.expanded.has(expandedID);
    detailsElement.addEventListener('toggle', function rememberExpandedOperation() { if (detailsElement.open) journalModel.expanded.add(expandedID); else journalModel.expanded.delete(expandedID); });
    detailsElement.append(element('summary', label('mail_journal_steps')));
    const timeline = element('ol', undefined, 'mail-journal-timeline');
    steps.forEach(function renderStep(step) {
      const entry = element('li');
      entry.dataset.tone = stageTone(step.Stage, step.AcceptedBy);
      entry.append(element('strong', stepLabel(step)), element('small', readableTime(step.CreatedAt), 'mail-journal-time'));
      const details = stepLines(step, operation.Sender);
      if (details.length) entry.append(element('p', details.join(' · ')));
      timeline.append(entry);
    });
    detailsElement.append(timeline);
    operationElement.append(detailsElement);
    const smtpAttempts = steps.filter(function smtpWork(step) { return step.Route === 'local' && step.Stage === 'attempt'; });
    const retrySteps = steps.filter(function retryWork(step) { return step.Route === 'local' && step.Stage === 'retry'; });
    const smtpStartedAt = smtpAttempts.length ? smtpAttempts[smtpAttempts.length - 1].CreatedAt : '';
    const retryAt = retrySteps.length ? retrySteps[retrySteps.length - 1].CreatedAt : '';
    const smtpAttemptActive = smtpAttempts.length > 0 && (!smtpStartedAt || !retryAt || retryAt <= smtpStartedAt);
    if (operation.Stage === 'retry') {
      const retryMessageID = operation.RetryMessageID || operation.MessageID;
      if (retryMessageID) operationElement.append(actionButton(label('mail_journal_cancel_retry'), { Action: 'cancel', OperationID: operation.ID, MessageID: retryMessageID, ServerID: inspection ? inspection.server : '' }));
    } else if (!smtpAttemptActive && !['accepted', 'failed', 'cancelled', 'recovery_complete', 'registration_complete', 'cancel_requested', 'cancel_too_late'].includes(operation.Stage) && operation.MessageID) {
      operationElement.append(actionButton(label('mail_journal_cancel'), { Action: 'cancel', OperationID: operation.ID, MessageID: inspection ? operation.MessageID : '', ServerID: inspection ? inspection.server : '' }));
    }
    if (operation.InitiatorIP) {
      const blockAction = blockButton(operation.OriginInstallationID, operation.InitiatorIP, operation.ID);
      if (blockAction) operationElement.append(blockAction);
    }
    return operationElement;
  }
  function renderOperations(operations) {
    const fragment = document.createDocumentFragment();
    const groups = new Map();
    operations.forEach(function groupOperation(operation) {
      const bucket = Math.floor(new Date(operation.CreatedAt).getTime() / 600000);
      const groupKey = operation.InitiatorIP ? [operation.OriginInstallationID, operation.InitiatorIP, operation.Kind, bucket].join('|') : operation.ID;
      if (!groups.has(groupKey)) groups.set(groupKey, []);
      groups.get(groupKey).push(operation);
    });
    groups.forEach(function renderGroup(groupedOperations) {
      if (groupedOperations.length < 5 || groupedOperations.some(function hasFailure(operation) { return stageTone(operation.Stage) === 'error'; })) { groupedOperations.forEach(function renderSingle(operation) { fragment.append(renderOperation(operation)); }); return; }
      const seriesElement = element('details', undefined, 'border-bottom py-2');
      seriesElement.append(element('summary', addressDescription(groupedOperations[0].InitiatorIP) + ' · ' + label('mail_journal_series') + ': ' + groupedOperations.length));
      groupedOperations.forEach(function renderSeriesOperation(operation) { seriesElement.append(renderOperation(operation)); });
      fragment.append(seriesElement);
    });
    if (!operations.length) fragment.append(element('p', label('mail_monitor_empty')));
    return fragment;
  }
  function renderSecurity() {
    document.querySelectorAll('[data-mail-blocks]').forEach(function renderBlockList(containerElement) {
      containerElement.replaceChildren();
      visibleBlocks().forEach(function renderBlock(block) {
        const rowElement = element('div', addressDescription(block.IP) + ' · ' + label(block.Scope === 'global' ? 'mail_journal_global' : 'mail_journal_local') + ' · ' + (block.ExpiresAt ? label('mail_journal_until') + ' ' + readableTime(block.ExpiresAt) : readableTime(block.CreatedAt)) + (block.Reason ? ' · ' + block.Reason : ''), 'small mb-2');
        const blockAction = blockButton(block.OriginInstallationID, block.IP);
        if (blockAction) rowElement.append(blockAction);
        containerElement.append(rowElement);
      });
    });
    document.querySelectorAll('[data-mail-abuse]').forEach(function renderAbuseList(containerElement) {
      containerElement.replaceChildren();
      (journalModel.snapshot.Abuse || []).forEach(function renderAbuse(summary) {
        const summaryElement = element('details', undefined, 'small border-top py-2');
        summaryElement.append(element('summary', addressDescription(summary.IP) + ' · ' + label('mail_journal_attempts') + ': ' + summary.Attempts + ' · ' + readableTime(summary.FirstAt) + ' — ' + readableTime(summary.LastAt)));
        (summary.Samples || []).forEach(function renderSample(sample) { summaryElement.append(element('p', sample, 'mb-1')); });
        if (summary.IP && summary.OriginInstallationID !== 'overflow') {
          const blockAction = blockButton(summary.OriginInstallationID, summary.IP);
          if (blockAction) summaryElement.append(blockAction);
        }
        containerElement.append(summaryElement);
      });
    });
  }
  function renderPagination(containerElement, pagination) {
    containerElement.replaceChildren(element('span', label('mail_monitor_page') + ' ' + pagination.Page + ' / ' + pagination.Pages + ' · ' + label('mail_monitor_total') + ': ' + pagination.Count));
    const links = [{URL: pagination.FirstURL, Label: label('mail_monitor_first')}, {URL: pagination.PreviousURL, Label: label('mail_monitor_previous')}];
    (pagination.Links || []).forEach(function pageLink(page) { links.push({ URL: page.URL, Label: String(page.Number), Current: page.Current }); });
    links.push({URL: pagination.NextURL, Label: label('mail_monitor_next')}, {URL: pagination.LastURL, Label: label('mail_monitor_last')});
    links.forEach(function renderLink(page) {
      if (!page.URL) return;
      const linkElement = element('a', page.Label, 'btn btn-sm ' + (page.Current ? 'btn-primary' : 'btn-outline-primary'));
      linkElement.href = page.URL;
      if (page.Current) linkElement.setAttribute('aria-current', 'page');
      containerElement.append(linkElement);
    });
  }
  function requestCounterPage(page) {
    const inspection = journalModel.counter;
    if (!inspection) return;
    if (!journalModel.connection || journalModel.connection.readyState !== WebSocket.OPEN) {
      counterDialog.querySelector('[data-mail-counter-status]').textContent = label('mail_journal_disconnected');
      return;
    }
    inspection.request = ++journalModel.counterSequence;
    inspection.page = page;
    counterDialog.querySelector('[data-mail-counter-status]').textContent = label('mail_journal_working');
    journalModel.connection.send(JSON.stringify({
      Action: 'inspect', ServerID: inspection.server, Stage: inspection.stage, Days: inspection.days,
      Page: page, RequestID: inspection.request, CSRF: settingsElement.dataset.csrf
    }));
  }
  function openCounter(trigger) {
    const scope = trigger.closest('[data-server-name]');
    const inspection = {
      trigger, server: trigger.dataset.mailServer, stage: trigger.dataset.mailStage,
      days: Number(trigger.dataset.mailDays), page: 1
    };
    journalModel.counter = inspection;
    counterDialog.querySelector('h2').textContent = [scope ? scope.dataset.serverName : inspection.server, trigger.getAttribute('aria-label')].join(' · ');
    counterDialog.querySelector('[data-mail-counter-results]').replaceChildren();
    counterDialog.querySelector('[data-mail-counter-pages]').replaceChildren();
    journalModel.feedback = '';
    showFeedback();
    counterDialog.showModal();
    requestCounterPage(1);
  }
  function renderCounter(response) {
    const inspection = journalModel.counter;
    if (!inspection || response.RequestID !== inspection.request) return;
    const status = counterDialog.querySelector('[data-mail-counter-status]');
    const results = counterDialog.querySelector('[data-mail-counter-results]');
    const navigation = counterDialog.querySelector('[data-mail-counter-pages]');
    if (response.CounterError) {
      status.textContent = label(response.CounterError, settingsElement.dataset.language === 'ru' ? 'Не удалось загрузить список писем' : 'Could not load the message list');
      results.replaceChildren();
      navigation.replaceChildren();
      return;
    }
    const normalized = normalizeSnapshot({ Servers: [{ MailOperations: response.Operations || [] }] });
    const operations = normalized.Servers[0].MailOperations;
    inspection.page = response.Page;
    status.textContent = operations.length ? label('mail_monitor_total') + ' ' + response.Count : label('mail_monitor_empty');
    results.replaceChildren(...operations.map(function renderCountedMessage(operation) { return renderOperation(operation, inspection); }));
    const pages = Math.ceil(response.Count / 50);
    navigation.replaceChildren();
    if (pages <= 1) return;
    for (const [page, key] of [[response.Page - 1, 'mail_monitor_previous'], [response.Page + 1, 'mail_monitor_next']]) {
      const button = element('button', label(key), 'btn btn-outline-secondary btn-sm');
      button.type = 'button';
      button.disabled = page < 1 || page > pages;
      button.addEventListener('click', function loadPage() { requestCounterPage(page); });
      navigation.append(button);
    }
    navigation.append(element('span', label('mail_monitor_page') + ' ' + response.Page + ' / ' + pages));
  }
  if (counterDialog) {
    document.querySelectorAll('[data-mail-stage][data-mail-days]').forEach(function bindCounter(trigger) {
      trigger.addEventListener('click', function selectCounter() { openCounter(trigger); });
    });
    counterDialog.addEventListener('close', function closeCounter() {
      const inspection = journalModel.counter;
      journalModel.counter = null;
      if (inspection) inspection.trigger.focus();
    });
  }
  function render() {
    if (!journalModel.snapshot) { showFeedback(); return; }
    (journalModel.snapshot.Servers || []).forEach(function renderServer(server) {
      document.querySelectorAll('[data-mail-journal]').forEach(function updateJournal(containerElement) { if (containerElement.dataset.mailJournal === server.Server.ID) containerElement.replaceChildren(renderOperations(server.MailOperations || [])); });
      document.querySelectorAll('[data-mail-pagination]').forEach(function updatePagination(containerElement) { if (containerElement.dataset.mailPagination === server.Server.ID) renderPagination(containerElement, server.MailPagination); });
      document.querySelectorAll('[data-mail-count]').forEach(function updateCounter(counterElement) {
        if (counterElement.dataset.mailServer !== server.Server.ID) return;
        const key = counterElement.dataset.mailCount;
        const day = Number(server.MailLastDay[key]) || 0;
        const history = Number(server.MailLast90Days[key]) || 0;
        counterElement.textContent = counterElement.dataset.mailDays ? String(counterElement.dataset.mailDays === '1' ? day : history) : day + ' / ' + history;
        if (key === 'Failed') {
          const badge = counterElement.closest('span');
          if (badge) {
            badge.classList.toggle('server-mail-error', day > 0);
            badge.classList.toggle('server-mail-warning', day === 0 && history > 0);
          }
        }
      });
    });
    if (securityView) renderSecurity();
    showFeedback();
  }
  function restoreJournalPosition() {
    if (!securityView || journalModel.initialPositionRestored) return;
    journalModel.initialPositionRestored = true;
    const fragment = new URL(window.location.href).hash;
    if (fragment !== '#mail-security' && !/^#mail-monitor-\d+$/.test(fragment)) return;
    const sectionElement = document.getElementById(fragment.slice(1));
    if (sectionElement) sectionElement.scrollIntoView({block: 'start'});
  }
  function connect() {
    const socketURL = new URL(window.location.href);
    socketURL.protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    socketURL.searchParams.set('mail_monitor_ws', '1');
    socketURL.searchParams.delete('expenses');
    if (securityView) {
      socketURL.searchParams.delete('server-settings');
      socketURL.searchParams.set('analytics', '');
      socketURL.searchParams.set('tab', 'security');
    } else {
      socketURL.searchParams.delete('analytics');
      socketURL.searchParams.delete('tab');
      socketURL.searchParams.set('server-settings', '');
    }
    socketURL.hash = '';
    journalModel.connection = new WebSocket(socketURL);
    journalModel.connection.addEventListener('open', function connected() {
      document.querySelectorAll('[data-mail-cancel-retry]').forEach(function enableRetryCancellation(button) { button.disabled = false; });
      journalModel.feedback = '';
      showFeedback();
      if (journalModel.counter) requestCounterPage(journalModel.counter.page);
    });
    journalModel.connection.addEventListener('message', function receiveSnapshot(messageEvent) {
      try {
        const response = JSON.parse(messageEvent.data);
        if (Object.hasOwn(response, 'RequestID')) {
          renderCounter(response);
          return;
        }
        if (response.Error) journalModel.feedback = response.Error;
        else if (response.Status) {
          journalModel.feedback = label('mail_journal_result_' + response.Status);
          if (journalModel.counter) requestCounterPage(journalModel.counter.page);
        }
        else {
          journalModel.snapshot = normalizeSnapshot(response);
          render();
          restoreJournalPosition();
          return;
        }
        render();
      } catch (parseError) { journalModel.feedback = String(parseError); showFeedback(); }
    });
    journalModel.connection.addEventListener('error', function connectionFailed() { journalModel.feedback = label('mail_journal_disconnected'); showFeedback(); });
    journalModel.connection.addEventListener('close', function disconnected() {
      document.querySelectorAll('[data-mail-cancel-retry]').forEach(function disableRetryCancellation(button) { button.disabled = true; });
      journalModel.feedback = label('mail_journal_disconnected'); showFeedback();
      if (!journalModel.retryTimer) journalModel.retryTimer = window.setTimeout(function reconnect() { journalModel.retryTimer = null; connect(); }, 3000);
    });
  }
  document.querySelectorAll('[data-mail-cancel-retry]').forEach(function bindRetryCancellation(button) {
    button.addEventListener('click', function cancelRetry() {
      sendCommand({ Action: 'cancel', OperationID: button.dataset.mailOperation, MessageID: button.dataset.mailCancelRetry });
    });
  });
  document.querySelectorAll('time[datetime]').forEach(function formatInitialTime(timeElement) { timeElement.textContent = readableTime(timeElement.dateTime); });
  connect();
})();
