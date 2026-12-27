(function prepareAccountCodeFields() {
  'use strict';
  const fragment = new URLSearchParams(window.location.hash.slice(1));
  const mailedCode = fragment.get('account-code') || '';
  const codeField = document.querySelector('input[autocomplete="one-time-code"]');
  if (fragment.has('account-code')) {
    history.replaceState(null, '', window.location.pathname + window.location.search);
  }
  if (!codeField) return;
  codeField.setAttribute('enterkeyhint', 'done');
  codeField.setAttribute('dir', 'ltr');
  var submittedFullCode = false;

  function normalizeAndSubmitFullCode() {
    var normalizedCode = String(codeField.value || '').replace(/\D/g, '').slice(0, 6);
    if (codeField.value !== normalizedCode) codeField.value = normalizedCode;
    if (normalizedCode.length !== 6 || submittedFullCode || !codeField.form) return;
    submittedFullCode = true;
    codeField.form.requestSubmit();
  }

  codeField.addEventListener('input', normalizeAndSubmitFullCode);
  codeField.addEventListener('change', function reflectAutofill() {
    codeField.dispatchEvent(new Event('input', {bubbles: true}));
  });
  codeField.addEventListener('paste', function reflectPaste() {
    window.setTimeout(normalizeAndSubmitFullCode, 0);
  });
  if (/^[0-9]{6}$/.test(mailedCode)) {
    codeField.value = mailedCode;
    codeField.dispatchEvent(new Event('input', {bubbles: true}));
  }
})();

(function followAccountDelivery() {
  'use strict';
  const panel = document.querySelector('[data-account-delivery-id]');
  if (!panel || !panel.dataset.accountDeliveryId || typeof WebSocket !== 'function') return;
  const endpoint = new URL(window.location.pathname, window.location.href);
  endpoint.protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const parameters = new URLSearchParams({mail_delivery_ws: '', id: panel.dataset.accountDeliveryId});
  if (panel.dataset.accountDeliveryProof) parameters.set('login_challenge', panel.dataset.accountDeliveryProof);
  if (panel.dataset.registrationDeliveryProof) parameters.set('registration_form_token', panel.dataset.registrationDeliveryProof);
  endpoint.search = parameters;
  const connection = new WebSocket(endpoint);
  const statusText = panel.querySelector('[data-account-delivery-status]');
  const deliveryLog = panel.querySelector('[data-account-delivery-log]');
  const russian = document.documentElement.lang === 'ru';
  connection.onmessage = function receiveDeliveryStatus(event) {
    try {
      const report = JSON.parse(event.data);
      const terminal = ['sent', 'failed', 'cancelled'].includes(report.status);
      panel.dataset.deliveryState = report.status === 'sent' ? 'success' : terminal ? 'danger' : 'warning';
      statusText.textContent = report.status === 'sent' ? panel.dataset.sent : report.status === 'failed' ? panel.dataset.failed : panel.dataset.pending;
      if (report.status === 'forwarding' && report.accepted_by === 'central_relay') statusText.textContent = panel.dataset.forwarding;
      if (report.status === 'cancelled') statusText.textContent = russian ? 'Отправка отменена.' : 'Delivery cancelled.';
      if (report.accepted_by === 'smtp_relay') statusText.textContent = russian ? 'Письмо принято SMTP-реле.' : 'The SMTP relay accepted the message.';
      if (report.error === 'Email code expired') statusText.textContent = russian ? 'Срок действия кода истёк.' : 'The email code expired.';
      deliveryLog.textContent = 'status=' + String(report.status) + '\nattempts=' + Number(report.attempts || 0);
      if (report.next_attempt_at && !terminal) deliveryLog.textContent += '\nnext_attempt_at=' + report.next_attempt_at;
      if (report.accepted_by) deliveryLog.textContent += '\naccepted_by=' + report.accepted_by;
      if (report.error) deliveryLog.textContent += '\n' + report.error;
      if (report.status === 'failed' && panel.dataset.registrationDeliveryProof) {
        document.dispatchEvent(new Event('registration-delivery-failed'));
      }
      if (terminal) connection.close();
    } catch (parseError) {
      panel.dataset.deliveryState = 'danger';
      statusText.textContent = panel.dataset.failed;
      connection.close();
    }
  };
  connection.onerror = function reportConnectionFailure() {
    panel.dataset.deliveryState = 'warning';
    statusText.textContent = panel.dataset.pending;
  };
})();

(function confirmAcceptedEmail() {
  'use strict';
  const confirmationForm = document.querySelector('[data-account-auto-confirm]');
  if (confirmationForm) confirmationForm.requestSubmit();
})();


(function prepareAccountCopyButtons() {
  'use strict';
  const tools = document.querySelector('[data-account-code-tools]');
  const copyLabel = tools ? tools.getAttribute('data-copy-label') || 'Copy' : 'Copy';
  const copySuccess = tools ? tools.getAttribute('data-copy-success') || 'Copied' : 'Copied';
  const copyError = tools ? tools.getAttribute('data-copy-error') || 'Copy failed' : 'Copy failed';

  async function copyText(text) {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      await navigator.clipboard.writeText(text);
      return;
    }
    const temporary = document.createElement('textarea');
    temporary.value = text;
    temporary.setAttribute('readonly', '');
    temporary.style.position = 'fixed';
    temporary.style.opacity = '0';
    document.body.appendChild(temporary);
    temporary.select();
    const copied = document.execCommand('copy');
    temporary.remove();
    if (!copied) throw new Error(copyError);
  }

  document.querySelectorAll('[data-copy-from]').forEach(function bindCopyButton(button) {
    const selector = button.getAttribute('data-copy-from');
    const source = selector ? document.querySelector(selector) : null;
    if (!source) return;
    button.addEventListener('click', async function copyAccountValue() {
      const original = button.textContent || copyLabel;
      button.disabled = true;
      try {
        await copyText(source.textContent || '');
        button.textContent = copySuccess;
      } catch (copyFailure) {
        button.textContent = copyError;
      }
      window.setTimeout(function restoreCopyButton() {
        button.textContent = original;
        button.disabled = false;
      }, 1400);
    });
  });
})();
