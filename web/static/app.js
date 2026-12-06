'use strict';

// The whole UI in one file, read top to bottom, built the way headnode's is (D-19):
//   1. helpers          h(), icons, formatting
//   2. api & dialogs    talking to the server, the pop-up forms, long tasks
//   3. pages            Overview, Nodes, Workloads, Pods, Network, Namespaces, Deploy, Cluster
//   4. sidebar
//   5. the loop         pick the page from the URL, fetch, draw, repeat every 5 s
//
// Nothing here is a security boundary: the server checks every request itself.

// ---------------------------------------------------------------- helpers

// kit:begin dom — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// h("div", {class: "x"}, "text", child) builds a DOM element. Strings become
// text nodes, never HTML: user names, host and pod names, and detail text come
// from people and machines, and anybody who can name a thing can name it
// "<img onerror=...>". So it must show up as plain text: never put such text
// into innerHTML.
function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [name, value] of Object.entries(attrs || {})) {
    if (value != null && value !== false) el.setAttribute(name, value);
  }
  for (const child of children.flat(Infinity)) {
    if (child != null && child !== false) el.append(child);
  }
  return el;
}

// An icon is one SVG path in a 16x16 box, built with createElementNS (SVG needs
// its own namespace) and still without innerHTML.
function icon(pathData) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  svg.setAttribute('viewBox', '0 0 16 16');
  const path = document.createElementNS(ns, 'path');
  path.setAttribute('d', pathData);
  svg.append(path);
  return svg;
}

// A button with a text label.
function button(label, className, onClick) {
  const b = h('button', { class: className, type: 'button' }, label);
  b.addEventListener('click', onClick);
  return b;
}

function pageHead(title, description, ...actions) {
  return h('header', { class: 'page-head' },
    h('div', {}, h('h1', {}, title), description ? h('p', { class: 'desc' }, description) : null),
    h('div', { class: 'page-actions' }, actions));
}

function sectionHead(title, description, ...actions) {
  return h('div', { class: 'section-head' },
    h('div', {}, h('h2', {}, title), description ? h('div', { class: 'sub' }, description) : null),
    h('div', { class: 'page-actions' }, actions));
}

function field(label, control, hint) {
  return h('label', { class: 'field' }, h('span', {}, label), control, hint ? h('span', { class: 'hint' }, hint) : null);
}

function input(attrs) {
  return h('input', { class: 'input', ...attrs });
}

function th(text, className) {
  return h('th', { class: className || null }, text);
}

function emptyText(text) {
  return h('div', { class: 'empty small' }, text);
}

// A status dot: green for good, amber for in progress, red for broken.
function dot(kind) {
  return h('span', { class: 'dot' + (kind && kind !== 'ok' ? ' ' + kind : '') });
}
// kit:end dom

// kit:begin icons — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The icons the kit's own helpers draw (16 by 16, for icon()). A tool's other
// icons are its own.
const ICON_COPY = 'M6 6h7v7.5H6zM3 10V2.5h7';
const ICON_CHECK = 'M3 8.5l3.2 3L13 4.5';
const ICON_MORE = 'M3 8h1.2M7.4 8h1.2M11.8 8h1.2';
// Copied from headnode web/app.js on 2026-12-04 (OD-34).
const ICON_EXTERNAL = 'M9 2.5h4.5V7M13.5 2.5L7.5 8.5M12 9.5v3A1 1 0 0 1 11 13.5H3.5a1 1 0 0 1-1-1V5A1 1 0 0 1 3.5 4h3';
// kit:end icons

const ICON_OVERVIEW = 'M2.5 2.5h4.5v4.5H2.5zM9 2.5h4.5v4.5H9zM2.5 9h4.5v4.5H2.5zM9 9h4.5v4.5H9z';
const ICON_NODES = 'M3 3h10v4H3zM3 9h10v4H3zM5.5 5h.01M5.5 11h.01';
const ICON_WORKLOADS = 'M8 2.5l5.5 3L8 8.5l-5.5-3zM2.5 8.5L8 11.5l5.5-3M2.5 11L8 14l5.5-3';
const ICON_PODS = 'M8 2l5.5 3v6L8 14l-5.5-3V5zM8 8v6M8 8L2.5 5M8 8l5.5-3';
const ICON_NETWORK = 'M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11zM2.5 8h11M8 2.5c1.7 1.6 2.5 3.4 2.5 5.5S9.7 11.9 8 13.5C6.3 11.9 5.5 10.1 5.5 8S6.3 4.1 8 2.5z';
const ICON_NAMESPACES = 'M2 4.5A1.5 1.5 0 0 1 3.5 3h2.6l1.4 1.5h5A1.5 1.5 0 0 1 14 6v5.5a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.5z';
const ICON_DEPLOY = 'M8 11V3M4.5 6.5L8 3l3.5 3.5M3 13h10';
const ICON_CLUSTER = 'M8 5.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM8 1.5v2M8 12.5v2M1.5 8h2M12.5 8h2M3.4 3.4l1.4 1.4M11.2 11.2l1.4 1.4M12.6 3.4l-1.4 1.4M4.8 11.2l-1.4 1.4';
const ICON_REFRESH = 'M2.5 8a5.5 5.5 0 0 1 9.4-3.9L13.5 5.7M13.5 2.5v3.2h-3.2M13.5 8a5.5 5.5 0 0 1-9.4 3.9L2.5 10.3M2.5 13.5v-3.2h3.2';
const ICON_DOWNLOAD = 'M8 3v8M4.5 7.5L8 11l3.5-3.5M3 13h10';
const ICON_PLUS = 'M8 3v10M3 8h10';
const ICON_LOGS = 'M2.5 3.5h11v9h-11zM5 7l2 1.5L5 10M8.5 10h2.5';
const ICON_DELETE = 'M3 4.5h10M6.5 4.5V3h3v1.5M4.5 4.5l.6 8.5h5.8l.6-8.5M7 7v4M9 7v4';
const ICON_CONFIG = 'M3 4h10M3 8h10M3 12h10M6 2.5v3M10 6.5v3M5 10.5v3';
const ICON_STORAGE = 'M3 4c0-1.1 2.2-2 5-2s5 .9 5 2-2.2 2-5 2-5-.9-5-2zM3 4v8c0 1.1 2.2 2 5 2s5-.9 5-2V4M3 8c0 1.1 2.2 2 5 2s5-.9 5-2';
const ICON_HISTORY = 'M4 2.5h8a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-9a1 1 0 0 1 1-1zM5.5 6h5M5.5 8.5h5M5.5 11h3';
const ICON_USERS = 'M6 7.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM2 13.5c0-2 1.8-3.5 4-3.5s4 1.5 4 3.5M10.5 3.5a2 2 0 1 1 0 4M11 10c1.8 0 3 1.2 3 3';
const ICON_SETTINGS = 'M8 10.2a2.2 2.2 0 1 0 0-4.4 2.2 2.2 0 0 0 0 4.4zM8 1.8v1.6M8 12.6v1.6M1.8 8h1.6M12.6 8h1.6M3.6 3.6l1.1 1.1M11.3 11.3l1.1 1.1M3.6 12.4l1.1-1.1M11.3 4.7l1.1-1.1';
const ICON_CHEVRON = 'M6 4l4 4-4 4';
const ICON_TOPOLOGY = 'M2.5 3.5h3.5v3H2.5zM10 2.5h3.5v3H10zM10 10.5h3.5v3H10zM6 5h2l2-1M8 5l2 7';
const ICON_HELM = 'M3 4.5L8 2l5 2.5v7L8 14l-5-2.5zM8 7v7M3 4.5L8 7l5-2.5';

// A button with a small picture in front of its label.
function iconButton(label, pathData, className, onClick) {
  const b = h('button', { class: className, type: 'button' }, icon(pathData), label);
  b.addEventListener('click', onClick);
  return b;
}

// A button that is only a picture, for actions that repeat on every row. The words
// move to the tooltip and to the accessible name.
function iconOnly(label, pathData, onClick, extraClass) {
  const b = h('button', {
    class: 'icon-button' + (extraClass ? ' ' + extraClass : ''), type: 'button', title: label, 'aria-label': label,
  }, icon(pathData));
  b.addEventListener('click', onClick);
  return b;
}

function count(n, singular, plural) {
  return n + ' ' + (n === 1 ? singular : plural || singular + 's');
}

// "5m", "3h", "2d": the age of an object, like kubectl shows it. The page key
// contains the current minute, so this stays right without the data changing.
function ageOf(iso) {
  if (!iso) return '—';
  const sec = Math.max(0, Math.floor((Date.now() - new Date(iso)) / 1000));
  if (sec < 60) return '<1m';
  if (sec < 3600) return Math.floor(sec / 60) + 'm';
  if (sec < 172800) return Math.floor(sec / 3600) + 'h';
  return Math.floor(sec / 86400) + 'd';
}

function check(control, label) {
  return h('label', { class: 'check' }, control, label);
}

// design.md §5, "Usage": normal below 80 %, warning from 80 %, danger from 95 %.
function usageClass(pct) {
  if (pct >= 95) return 'danger';
  if (pct >= 80) return 'warn';
  return '';
}

function usageBar(label, text, pct) {
  const fill = h('div', { class: 'bar-fill' });
  fill.style.width = Math.min(100, pct) + '%'; // set through the DOM: an inline style attribute is blocked by the CSP
  return h('div', { class: 'usage ' + usageClass(pct) },
    h('div', { class: 'usage-text' },
      h('span', { class: 'sub' }, label),
      h('span', { class: 'num' }, text + ' · ' + pct + '%')),
    h('div', { class: 'bar' }, fill));
}

// What the page shows in place of a table when kubectl could not answer.
function listNotice(list) {
  return h('div', { class: 'notice' }, list.error, ' ', h('a', { href: '#/cluster' }, 'Open Cluster'));
}

// A tag for the roles of a node, the kind of a workload, and so on.
function tag(text, className) {
  return h('span', { class: 'tag' + (className ? ' ' + className : '') }, text);
}

// Bracket IPv6 literals when joining a host and port (like Go's net.JoinHostPort).
function hostPort(host, port) {
  return (host.includes(':') && !host.startsWith('[') ? '[' + host + ']' : host) + ':' + port;
}

// `k3s --version` prints "k3s version v1.28.10+k3s1 (abc123)": extract "v1.28.10+k3s1".
function k3sVersionTag(v) {
  const m = (v || '').match(/v\d+\.\d+\.\d+(?:-rc\d+)?(?:\+k3s\d+)?/);
  return m ? m[0] : '';
}

// ---------------------------------------------------------- api & dialogs

// kit:begin api — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// One place for talking to the server. It never throws on an HTTP error: the
// caller looks at ok / status / data. data is always an object, and when ok is
// false data.error always holds a sentence to show, so a caller never has to
// guard against a missing body (OD-32). A 401 anywhere but the login itself
// means the session is over (it expired, or somebody ended it), so it goes
// back to the login page at once.
async function api(method, path, body) {
  const options = { method };
  if (body !== undefined) {
    options.headers = { 'Content-Type': 'application/json' };
    options.body = JSON.stringify(body);
  }
  let resp;
  try {
    resp = await fetch(path, options);
  } catch (err) {
    return { ok: false, status: 0, data: { error: 'Cannot reach the server.' } };
  }
  let data = null;
  try { data = await resp.json(); } catch (err) { /* no body, or not JSON */ }
  if (!data || typeof data !== 'object') data = {};
  if (!resp.ok && !data.error) data.error = 'Request failed (HTTP ' + resp.status + ').';
  if (resp.status === 401 && path !== '/api/login') sessionEnded();
  return { ok: resp.ok, status: resp.status, data };
}

function sessionEnded() {
  if (me) showLogin('Your session ended. Log in again.');
}

// The usual onSubmit of a dialog: send the request, and give back the error
// sentence when it failed, or nothing when it worked.
async function submitting(method, path, body) {
  const r = await api(method, path, body);
  return r.ok ? null : r.data.error;
}
// kit:end api

// For the pages. Unlike api() this throws, because a page that cannot be loaded
// is shown as "Cannot reach the server" by the loop.
async function fetchJSON(path) {
  const resp = await fetch(path);
  if (resp.status === 401) {
    sessionEnded();
    throw new Error('HTTP 401');
  }
  if (!resp.ok) throw new Error('HTTP ' + resp.status);
  return resp.json();
}

// Reads a task's progress from a POST. The server answers with Server-Sent Events,
// but EventSource can only make GET requests, and a GET must never start a task
// (a web page of anyone else could do that). So the stream is read by hand: events
// are separated by an empty line, and each has "event:" and one or more "data:" lines.
//
// onLine is called for each line of output. The result is {ok} or {ok: false, error}.
async function streamTask(path, body, onLine, signal) {
  let resp;
  try {
    resp = await fetch(path, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}), signal,
    });
  } catch (err) {
    if (err && err.name === 'AbortError') return { ok: true, aborted: true };
    return { ok: false, error: 'Cannot reach the server.' };
  }
  if (!resp.ok || !resp.body) {
    if (resp.status === 401) sessionEnded();
    let data = null;
    try { data = await resp.json(); } catch (err) { /* not JSON */ }
    return { ok: false, error: (data && data.error) || 'Request failed (HTTP ' + resp.status + ').' };
  }

  const reader = resp.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  let result = { ok: false, error: 'The connection closed before the task finished.' };
  for (;;) {
    let chunk;
    try {
      chunk = await reader.read();
    } catch (err) {
      if (signal && signal.aborted) return { ok: true, aborted: true };
      break;
    }
    if (chunk.done) break;
    buffer += decoder.decode(chunk.value, { stream: true });

    let end;
    while ((end = buffer.indexOf('\n\n')) >= 0) {
      const frame = buffer.slice(0, end);
      buffer = buffer.slice(end + 2);
      if (frame.startsWith(':')) continue;
      let event = 'message';
      const data = [];
      for (const line of frame.split('\n')) {
        if (line.startsWith('event: ')) event = line.slice(7);
        else if (line.startsWith('data: ')) data.push(line.slice(6));
      }
      const text = data.join('\n');
      if (event === 'done') result = { ok: true };
      else if (event === 'error') result = { ok: false, error: text };
      else onLine(text);
    }
  }
  return result;
}

// kit:begin copy — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The clipboard API only works on https and localhost, and a dashboard is often
// opened over plain http on a LAN address. So when it refuses, a hidden text box
// is selected and copied the old way. The box goes inside the open dialog if
// there is one: the rest of the page cannot be focused while a dialog is modal.
async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch (err) { /* not allowed here: use the old way */ }
  const box = h('textarea', { class: 'clipboard-helper', readonly: '' });
  box.value = text;
  (document.querySelector('dialog[open]') || document.body).append(box);
  box.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch (err) { /* ok stays false */ }
  box.remove();
  return ok;
}

function copyButton(label, getText) {
  const b = h('button', { class: 'btn btn-small', type: 'button' }, icon(ICON_COPY), label);
  b.addEventListener('click', async () => {
    const ok = await copyText(getText());
    b.replaceChildren(icon(ok ? ICON_CHECK : ICON_COPY), ok ? 'Copied' : 'Could not copy');
    setTimeout(() => b.replaceChildren(icon(ICON_COPY), label), 1500);
  });
  return b;
}

// A line to copy: the text, and a Copy button.
function codeBlock(text) {
  return h('div', { class: 'code-block' }, h('pre', {}, text), copyButton('Copy', () => text));
}
// kit:end copy

function downloadBlob(blob, filename) {
  const url = URL.createObjectURL(blob);
  const link = h('a', { href: url, download: filename });
  document.body.append(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

// ------------------------------------------------------ show-command mode (OD-02)
//
// Every page, dialog and result says which command it runs, so the next time it
// can be typed by hand: the exam is in a terminal. Everything built here has the
// class "cmd", and the Show commands toggle in Settings hides them all.

const COMMANDS_KEY = 'orchestra-node-commands';
const LEGACY_COMMANDS_KEY = 'k3s-manager.show-commands';

function commandsOn() {
  try {
    const val = localStorage.getItem(COMMANDS_KEY);
    if (val !== null) return val !== 'off';
    const legacy = localStorage.getItem(LEGACY_COMMANDS_KEY);
    if (legacy !== null) {
      localStorage.setItem(COMMANDS_KEY, legacy);
      localStorage.removeItem(LEGACY_COMMANDS_KEY);
      return legacy !== 'off';
    }
    return true;
  } catch (err) {
    return true; // storage is blocked (private window): the default, on
  }
}

function setCommandsOn(on) {
  try {
    localStorage.setItem(COMMANDS_KEY, on ? 'on' : 'off');
    localStorage.removeItem(LEGACY_COMMANDS_KEY);
  } catch (err) { /* not remembered, still applied */ }
  document.body.classList.toggle('hide-commands', !on);
}

function commandsSwitch() {
  const box = h('input', { type: 'checkbox' });
  box.checked = commandsOn();
  box.addEventListener('change', () => setCommandsOn(box.checked));
  return h('label', { class: 'toggle', title: 'Show the command behind every page and button' }, box, 'Show commands');
}

// A labelled code block with a Copy button: "Will run", "Ran", "By hand".
function commandsBlock(label, lines) {
  if (!lines || lines.length === 0) return null;
  return h('div', { class: 'cmd' }, h('div', { class: 'cmd-label' }, label), codeBlock(lines.join('\n')));
}

// The commands that really ran, as the server reported them.
function ranBlock(result) {
  return commandsBlock('Ran', result.data.commands);
}

// "By hand" under a page's description: what filled the page (from the server),
// then a few related commands worth knowing (written here, per page).
function byHand(lists, related) {
  const lines = [];
  for (const list of lists) {
    for (const line of (list && list.commands) || []) {
      if (!lines.includes(line)) lines.push(line);
    }
  }
  const ranSomething = lines.length > 0;
  for (const line of related || []) {
    if (!lines.includes(line)) lines.push(line);
  }
  return h('div', { class: 'cmd by-hand' },
    h('div', { class: 'cmd-label' }, 'By hand'),
    codeBlock(lines.join('\n')),
    ranSomething
      ? h('div', { class: 'sub cmd-note' }, 'The first lines filled this page. The dashboard also adds -o json to read the answers: by hand you would leave it out.')
      : null);
}

// What an action will run, shown in its dialog before the button is pressed.
//
// The server builds the real arguments (internal/k3s), and the "Ran" block after
// the action shows what it really ran. This function mirrors those arguments by
// hand so the person can read them first. Keep the two in step when one changes.
function previewCommand(action, t) {
  const ns = t.namespace ? ' -n ' + t.namespace : '';
  const ref = t.kind + '/' + t.name;
  switch (action) {
    case 'scale': return ['kubectl scale ' + ref + ns + ' --replicas=' + t.replicas];
    case 'restart': return ['kubectl rollout restart ' + ref + ns];
    case 'history': return ['kubectl rollout history ' + ref + ns];
    case 'undo': return ['kubectl rollout undo ' + ref + ns, 'kubectl rollout status ' + ref + ns + ' --timeout=120s'];
    case 'image': return ['kubectl set image ' + ref + ' ' + t.container + '=' + t.image + ns, 'kubectl rollout status ' + ref + ns + ' --timeout=120s'];
    case 'delete-workload': {
      const lines = ['kubectl delete ' + ref + ns + ' --wait=false'];
      if (t.kind === 'deployment') {
        for (const extra of ['service/' + t.name + '-svc', 'ingress.networking.k8s.io/' + t.name + '-ingress',
          'middlewares.traefik.io/' + t.name + '-retry', 'serverstransports.traefik.io/' + t.name + '-transport']) {
          lines.push('kubectl delete ' + extra + ns + ' --ignore-not-found --wait=false');
        }
      }
      return lines;
    }
    case 'cordon': return ['kubectl cordon ' + t.name];
    case 'uncordon': return ['kubectl uncordon ' + t.name];
    case 'drain': return ['kubectl drain ' + t.name + ' --ignore-daemonsets --delete-emptydir-data --timeout=120s'];
    case 'delete-node': return ['kubectl delete node ' + t.name];
    case 'delete-pod': return ['kubectl delete pod ' + t.name + ns + ' --wait=false'];
    case 'exec': return ['kubectl exec ' + t.name + ns + (t.container ? ' -c ' + t.container : '') + ' -- ' + t.command];
    case 'create-namespace': return ['kubectl create namespace ' + t.name];
    case 'delete-namespace': return ['kubectl delete namespace ' + t.name + ' --wait=false'];
    case 'delete-configmap': return ['kubectl delete configmap ' + t.name + ns];
    case 'delete-secret': return ['kubectl delete secret ' + t.name + ns];
    case 'delete-pvc': return ['kubectl delete pvc ' + t.name + ns + ' --wait=false'];
    case 'service': return ['systemctl ' + t.action + ' k3s'];
    case 'install': return ['curl -sfL https://get.k3s.io | ' + (t.version ? 'INSTALL_K3S_VERSION=' + t.version + ' ' : '') + 'sh -s -'];
    case 'upgrade': return ['curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=' + t.version + ' sh -s -'];
    case 'uninstall': return ['/usr/local/bin/k3s-uninstall.sh'];
    case 'traefik': return t.enable
      ? ['# remove "traefik" from the disable: list in /etc/rancher/k3s/config.yaml', 'systemctl restart k3s']
      : ['# add "traefik" to the disable: list in /etc/rancher/k3s/config.yaml',
        'kubectl -n kube-system delete helmcharts.helm.cattle.io traefik traefik-crd --ignore-not-found',
        'kubectl -n kube-system delete deployment,daemonset,service -l app.kubernetes.io/name=traefik --ignore-not-found',
        'systemctl restart k3s'];
    case 'fast-node': return [
      '# ' + (t.enable ? 'add' : 'remove') + ' node-monitor-grace-period=16s and node-monitor-period=4s under kube-controller-manager-arg: in /etc/rancher/k3s/config.yaml',
      'systemctl restart k3s'];
    case 'apply': return t.diff
      ? ['kubectl diff -f ' + t.file]
      : ['kubectl apply -f ' + t.file + (t.dryRun ? ' --dry-run=server' : '')];
    case 'trigger-cronjob': return ['kubectl create job ' + t.name + '-manual -n ' + t.namespace + ' --from=cronjob/' + t.name];
    case 'etcd-snapshot-save': return ['k3s etcd-snapshot save'];
    case 'etcd-snapshot-delete': return ['k3s etcd-snapshot delete ' + t.name];
    case 'helm-rollback': return ['helm rollback ' + t.name + (t.revision > 0 ? ' ' + t.revision : '') + ns];
    case 'helm-upgrade': return ['helm upgrade ' + t.name + ' ' + t.chart + ns];
  }
  return [];
}

function previewBlock(action, target) {
  return commandsBlock('Will run', previewCommand(action, target));
}

// What an action answered: the commands that ran, then their output.
function resultNodes(result) {
  const output = result.ok ? result.data.output : result.data.error;
  return [ranBlock(result), output ? h('pre', { class: 'log log-short' }, output) : h('p', { class: 'sub' }, 'Done, with no output.')];
}

function resultDialog(title, result) {
  openDialog({ title, body: resultNodes(result), submitLabel: 'Close', cancelLabel: null, wide: true, onSubmit: async () => null });
}

// A pop-up form on the browser's own <dialog> element: it traps focus, closes on
// Esc and dims the page. It lives outside #view, so the redraw of the page never
// wipes what is being typed.
//
// onSubmit returns one of:
//   null / undefined  success, close the dialog
//   a string          an error to show, the dialog stays open
//   an array of nodes success with a result to show (the join command)
// keepOpen: on success the dialog stays open, for one that shows its own result.
function openDialog({ title, body, submitLabel, cancelLabel = 'Cancel', danger = false, wide = false, keepOpen = false, onSubmit, onClose }) {
  const heading = h('h2', { class: 'dialog-title' }, title);
  const error = h('div', { class: 'form-error', role: 'alert' });
  const submit = h('button', { class: danger ? 'btn btn-danger' : 'btn btn-primary', type: 'submit' }, submitLabel);
  const cancel = cancelLabel ? button(cancelLabel, 'btn', () => dlg.close()) : h('span');
  const form = h('form', {}, heading, body, error, h('div', { class: 'dialog-actions' }, cancel, submit));
  const dlg = h('dialog', { class: wide ? 'dialog dialog-wide' : 'dialog' }, form);

  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    submit.disabled = true;
    error.textContent = '';
    const result = await onSubmit();
    if (Array.isArray(result)) {
      const done = button('Done', 'btn btn-primary', () => dlg.close());
      // replaceChildren does not unpack arrays, unlike h(), so spread the result.
      form.replaceChildren(heading, ...result, h('div', { class: 'dialog-actions end' }, done));
      return;
    }
    if (result) {
      error.textContent = result;
      submit.disabled = false;
      return;
    }
    if (keepOpen) { // the dialog shows its own result and is used again (Run a command)
      submit.disabled = false;
      return;
    }
    dlg.close();
  });
  // However it was closed, show the latest data.
  dlg.addEventListener('close', () => {
    if (onClose) onClose();
    dlg.remove();
    refreshNow();
  });

  document.body.append(dlg);
  dlg.showModal();
}

function messageDialog(title, text) {
  openDialog({ title, body: [h('p', {}, text)], submitLabel: 'OK', cancelLabel: null, onSubmit: async () => null });
}

// "Delete X? ..." Dangerous actions always go through here and name the object
// (design.md §5). onConfirm returns what api() returns. preview is the "Will run"
// block. On success the dialog shows what ran and what it printed, instead of just
// closing: that is the moment the command is worth reading.
function confirmDialog({ title, message, confirmLabel, onConfirm, danger = true, preview = null }) {
  openDialog({
    title,
    body: [h('p', {}, message), preview],
    submitLabel: confirmLabel,
    danger,
    onSubmit: async () => {
      const result = await onConfirm();
      return result.ok ? resultNodes(result) : result.data.error;
    },
  });
}

// The text of kubectl describe, kubectl logs, config.yaml and so on, after the
// commands that produced it.
function textDialog(title, text, commands) {
  const log = h('pre', { class: 'log' }, text);
  openDialog({
    title, body: [commandsBlock('Ran', commands), log],
    submitLabel: 'Close', cancelLabel: null, wide: true, onSubmit: async () => null,
  });
}

async function describeDialog(title, path) {
  const ran = h('div');
  const log = h('pre', { class: 'log' }, 'Loading…');
  openDialog({
    title,
    body: [ran, log, h('p', { class: 'sub' }, 'Look at the Events at the bottom first: that is where Kubernetes says what went wrong.')],
    submitLabel: 'Close', cancelLabel: null, wide: true, onSubmit: async () => null,
  });
  const result = await api('GET', path);
  ran.replaceChildren(ranBlock(result) || '');
  log.textContent = result.ok ? result.data.output : result.data.error;
}

// A long task (install, upgrade, drain, join): a window with the live output.
// Closing the window does not stop the task: the server runs it to the end.
function runTask(title, path, body) {
  const status = h('div', { class: 'log-status sub' }, 'Running…');
  const log = h('pre', { class: 'log', tabindex: '0' });
  const copy = copyButton('Copy log', () => log.textContent);
  const close = button('Close', 'btn btn-primary', () => dlg.close());
  const dlg = h('dialog', { class: 'dialog dialog-wide' },
    h('h2', { class: 'dialog-title' }, title),
    status,
    log,
    h('p', { class: 'sub' }, 'Closing this window does not stop the task.'),
    h('div', { class: 'dialog-actions' }, copy, close));
  dlg.addEventListener('close', () => {
    dlg.remove();
    refreshNow();
  });
  document.body.append(dlg);
  dlg.showModal();

  streamTask(path, body, (line) => {
    log.append(line + '\n');
    log.scrollTop = log.scrollHeight;
  }).then((result) => {
    status.replaceChildren(result.ok
      ? h('span', {}, dot('ok'), 'Done')
      : h('span', { class: 'danger' }, 'Failed: ' + result.error));
    loadServerLine(); // k3s may have been started, stopped or replaced
  });
}

// kit:begin menu — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The menu of a "⋯" button. At most one is open at a time.
let openMenu = null;

function closeMenu() {
  if (!openMenu) return;
  openMenu.menu.remove();
  // so the user button does not stay marked as open
  const trigger = openMenu.anchor.querySelector('[aria-expanded="true"]');
  if (trigger) trigger.setAttribute('aria-expanded', 'false');
  openMenu = null;
}

// items: [{label, run, danger}]
function rowMenu(items, label) {
  const anchor = h('div', { class: 'menu-anchor' });
  const trigger = h('button', { class: 'icon-button', type: 'button', title: label || 'More actions', 'aria-label': label || 'More actions' }, icon(ICON_MORE));
  trigger.addEventListener('click', () => {
    const wasOpen = openMenu && openMenu.anchor === anchor;
    closeMenu();
    if (wasOpen) return;
    const menu = h('div', { class: 'menu', role: 'menu' },
      items.filter(Boolean).map((item) => button(item.label, 'menu-item' + (item.danger ? ' danger-text' : ''), () => {
        closeMenu();
        item.run();
      })));
    anchor.append(menu);
    openMenu = { anchor, menu };
  });
  anchor.append(trigger);
  return anchor;
}

document.addEventListener('mousedown', (event) => {
  if (openMenu && !event.target.closest('.menu-anchor')) closeMenu();
});
document.addEventListener('keydown', (event) => {
  if (event.key === 'Escape') closeMenu();
});
// kit:end menu

// kit:begin user — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// Copied from headnode web/app.js (renderUserBox) on 2026-12-04, OD-31.
const PICTURE = '/sadaharu.jpg'; // the same picture for every user (headnode's D-69)

function roleLabel(role) {
  return role.charAt(0).toUpperCase() + role.slice(1);
}

// The user block at the bottom of the sidebar: picture, name and role as one
// button. It opens a small menu with Profile and Log out, so a stray click
// cannot log anyone out (headnode's docs/design.md).
function userBlock() {
  const anchor = h('div', { class: 'menu-anchor user-anchor' });
  const trigger = h('button', { class: 'user user-button', type: 'button', 'aria-haspopup': 'menu', 'aria-expanded': 'false' },
    h('img', { class: 'avatar', src: PICTURE, alt: '' }),
    h('div', { class: 'user-text' },
      h('div', { class: 'user-name' }, me.username),
      h('div', { class: 'sub' }, roleLabel(me.role))));
  trigger.addEventListener('click', () => {
    const wasOpen = openMenu && openMenu.anchor === anchor;
    closeMenu();
    if (wasOpen) return;
    const profile = h('a', { class: 'menu-item', href: '#/profile', role: 'menuitem' }, 'Profile');
    profile.addEventListener('click', () => closeMenu());
    const logOut = button('Log out', 'menu-item danger-text', async () => {
      closeMenu();
      await api('POST', '/api/logout');
      showLogin();
    });
    const menu = h('div', { class: 'menu user-menu', role: 'menu' }, profile, logOut);
    anchor.append(menu);
    openMenu = { anchor, menu };
    trigger.setAttribute('aria-expanded', 'true');
  });
  anchor.append(trigger);
  return anchor;
}
// kit:end user

// Namespace chosen in the filter of Workloads, Pods and Network. "all" is every one.
let nsFilter = 'all';

function namespaceSelect(namespaces) {
  const select = h('select', { class: 'input input-small', 'aria-label': 'Namespace' },
    h('option', { value: 'all' }, 'All namespaces'),
    namespaces.map((n) => h('option', { value: n.name }, n.name)));
  select.value = nsFilter;
  if (select.value !== nsFilter) { // the namespace was deleted since
    nsFilter = 'all';
    select.value = 'all';
  }
  select.addEventListener('change', () => {
    nsFilter = select.value;
    refreshNow();
  });
  return select;
}

// ------------------------------------------------------------- Overview

async function loadOverview() {
  return fetchJSON('/api/overview');
}

// A pod is healthy when it finished its work, or runs with all containers ready.
function podState(pod) {
  const s = pod.status;
  if (s === 'Succeeded' || s === 'Completed') return 'ok';
  if (s === 'Running') {
    const [ready, total] = pod.ready.split('/');
    return ready === total ? 'ok' : 'warn';
  }
  if (['Pending', 'ContainerCreating', 'PodInitializing', 'Terminating'].includes(s)) return 'warn';
  return 'bad'; // CrashLoopBackOff, ImagePullBackOff, Error, Failed, Evicted, ...
}

function stat(number, label) {
  return h('div', { class: 'stat' }, h('div', { class: 'stat-number' }, number), h('div', { class: 'stat-label' }, label));
}

function renderOverview(d) {
  const head = pageHead('Overview', 'The state of the k3s cluster on this machine.');

  if (!d.status.installed) {
    return [head, h('div', { class: 'empty' },
      'k3s is not installed on this machine.',
      isAdmin() ? h('div', {}, h('a', { class: 'btn btn-primary', href: '#/cluster' }, 'Set up the cluster')) : null)];
  }
  if (!d.status.running) {
    return [head, h('div', { class: 'notice' }, 'k3s is installed but not running.', ' ',
      h('a', { href: '#/cluster' }, 'Open Cluster'))];
  }
  const hand = byHand([d],
    ['kubectl get events -A --sort-by=.lastTimestamp', 'kubectl get pods -A -o wide', 'kubectl top nodes']);
  if (d.error) return [head, hand, listNotice(d)];

  const nodes = d.nodes || [];
  const pods = d.pods || [];
  const workloads = d.workloads || [];
  const namespaces = d.namespaces || [];
  const events = d.events || [];
  const warnings = events.filter((e) => e.type === 'Warning');
  const attention = pods.filter((p) => podState(p) !== 'ok');

  const nodesTable = h('table', {},
    h('thead', {}, h('tr', {}, th('Node'), th('Status'), th('CPU'), th('Memory'))),
    h('tbody', {}, nodes.map((n) => h('tr', {},
      h('td', {}, h('a', { class: 'name', href: '#/nodes' }, n.name)),
      h('td', {}, nodeStatus(n)),
      h('td', {}, n.has_metrics ? usageBar('', n.cpu, n.cpu_percent) : h('span', { class: 'sub' }, '—')),
      h('td', {}, n.has_metrics ? usageBar('', n.memory, n.memory_percent) : h('span', { class: 'sub' }, '—'))))));

  const attentionTable = attention.length === 0
    ? emptyText('Every pod is running.')
    : h('table', {},
      h('thead', {}, h('tr', {}, th('Pod'), th('Status'), th('Restarts'), th('Node', 'col-hide'))),
      h('tbody', {}, attention.map((p) => h('tr', {},
        h('td', {}, h('a', { class: 'name', href: '#/pods' }, p.name), h('div', { class: 'sub' }, p.namespace)),
        h('td', {}, dot(podState(p)), p.status),
        h('td', { class: 'num' }, String(p.restarts)),
        h('td', { class: 'col-hide sub' }, p.node || '—')))));

  return [
    head,
    hand,
    h('div', { class: 'stats' },
      stat(nodes.filter((n) => n.ready).length + ' / ' + nodes.length, 'nodes ready'),
      stat(pods.length - attention.length + ' / ' + pods.length, 'pods healthy'),
      stat(workloads.filter((w) => w.ready === w.desired).length + ' / ' + workloads.length, 'workloads up to date'),
      stat(String(namespaces.length), 'namespaces'),
      stat(String(warnings.length), 'recent warnings')),
    sectionHead('Nodes', null, h('a', { class: 'btn btn-small', href: '#/nodes' }, 'Manage')),
    nodesTable,
    sectionHead('Pods that need attention', null, h('a', { class: 'btn btn-small', href: '#/pods' }, 'All pods')),
    attentionTable,
    sectionHead('Recent events', 'Warnings are marked. They usually say why something is not working.'),
    commandsBlock('By hand', ['kubectl get events -A --sort-by=.lastTimestamp']),
    eventsTable(events),
  ];
}

function eventsTable(events) {
  if (events.length === 0) return emptyText('No events.');
  return h('table', {},
    h('thead', {}, h('tr', {}, th('Reason'), th('Object'), th('Message'), th('Last', 'col-hide'))),
    h('tbody', {}, events.map((e) => h('tr', { class: e.type === 'Warning' ? 'warning-event' : null },
      h('td', {}, h('div', { class: 'name' }, e.reason), e.type === 'Warning' ? tag('Warning', 'tag-warn') : null),
      h('td', {}, e.object, h('div', { class: 'sub' }, e.namespace)),
      h('td', { class: 'message' }, e.message, e.count > 1 ? h('span', { class: 'sub' }, ' (×' + e.count + ')') : null),
      h('td', { class: 'col-hide sub num' }, ageOf(e.last))))));
}

// ----------------------------------------------------------------- Nodes

async function loadNodes() {
  const [status, nodes] = await Promise.all([fetchJSON('/api/status'), fetchJSON('/api/nodes')]);
  return { status, nodes };
}

function nodeStatus(node) {
  return h('span', {},
    dot(node.ready ? 'ok' : 'bad'), node.ready ? 'Ready' : 'Not ready',
    node.unschedulable ? tag('Cordoned', 'tag-warn') : null);
}

function renderNodes(d) {
  const addWorker = isAdmin() && !d.status.remote ? iconButton('Add worker node', ICON_PLUS, 'btn btn-primary', () => addWorkerDialog(d.status)) : null;
  const head = pageHead('Nodes', 'The machines of the cluster. Add a worker to run more pods.', addWorker);
  const hand = byHand([d.nodes], ['kubectl get nodes -o wide', 'kubectl describe node <node>', 'kubectl cordon <node>', 'kubectl drain <node> --ignore-daemonsets']);
  if (d.nodes.error) return [head, hand, listNotice(d.nodes)];
  const nodes = d.nodes.items;

  const rows = nodes.map((n) => h('tr', {},
    h('td', {}, h('div', { class: 'name' }, n.name), h('div', { class: 'sub' }, n.roles.join(', '))),
    h('td', {},
      h('div', {}, nodeStatus(n)),
      n.wireguard ? h('div', { class: 'sub' }, dot(n.wireguard === 'up' ? 'ok' : 'warn'), 'WireGuard ' + n.wireguard) : null),
    h('td', { class: 'col-hide' },
      h('div', { class: 'num' }, n.internal_ip || '—', n.external_ip ? h('span', { class: 'sub' }, ' internal') : null),
      n.external_ip ? h('div', { class: 'num' }, n.external_ip, h('span', { class: 'sub' }, ' external')) : null,
      h('div', { class: 'sub' }, n.version)),
    h('td', { class: 'col-hide' }, n.has_metrics
      ? [usageBar('CPU', n.cpu, n.cpu_percent), usageBar('RAM', n.memory, n.memory_percent)]
      : h('span', { class: 'sub', title: 'metrics-server has not answered yet' }, '—')),
    h('td', { class: 'sub num col-hide' }, ageOf(n.created)),
    h('td', { class: 'col-act' }, rowMenu(nodeMenu(n)))));

  return [
    head,
    hand,
    h('div', { class: 'toolbar' }, h('span', { class: 'pill' }, count(nodes.length, 'node') + ' · ' + nodes.filter((n) => n.ready).length + ' ready')),
    nodes.length === 0 ? emptyText('No nodes.') : h('table', {},
      h('thead', {}, h('tr', {}, th('Node'), th('Status'), th('Address', 'col-hide'), th('Usage', 'col-hide'), th('Age', 'col-hide'), th('Action', 'col-act'))),
      h('tbody', {}, rows)),
  ];
}

function nodeMenu(node) {
  const url = '/api/nodes/' + encodeURIComponent(node.name);
  const isControl = node.roles.some((r) => r === 'control-plane' || r === 'master');
  const items = [{ label: 'Details', run: () => describeDialog('Node ' + node.name, url + '/describe') }];
  if (canOperate()) {
    items.push(
      node.unschedulable
        ? { label: 'Uncordon…', run: () => cordonDialog(node, 'uncordon') }
        : { label: 'Cordon…', run: () => cordonDialog(node, 'cordon') },
      { label: 'Drain…', run: () => drainDialog(node) });
  }
  if (isAdmin()) {
    items.push({ label: 'Delete…', danger: true, run: () => deleteNodeDialog(node, isControl) });
  }
  return items;
}

function cordonDialog(node, action) {
  confirmDialog({
    title: (action === 'cordon' ? 'Cordon ' : 'Uncordon ') + node.name + '?',
    message: action === 'cordon'
      ? 'No new pod is placed on this node. The pods already on it keep running.'
      : 'The node takes new pods again.',
    confirmLabel: action === 'cordon' ? 'Cordon' : 'Uncordon',
    danger: false,
    preview: previewBlock(action, { name: node.name }),
    onConfirm: () => api('POST', '/api/nodes/' + encodeURIComponent(node.name) + '/' + action),
  });
}

function drainDialog(node) {
  openDialog({
    title: 'Drain ' + node.name + '?',
    body: [
      h('p', {}, 'The node is cordoned and its pods are moved to other nodes. Pods that belong to a DaemonSet stay, and data in emptyDir volumes is lost.'),
      h('p', { class: 'sub' }, 'Use this before you shut the machine down or upgrade it. Uncordon it afterwards to let pods come back.'),
      previewBlock('drain', { name: node.name }),
    ],
    submitLabel: 'Drain node',
    onSubmit: async () => {
      runTask('Drain ' + node.name, '/api/nodes/' + encodeURIComponent(node.name) + '/drain');
      return null;
    },
  });
}

function deleteNodeDialog(node, isControl) {
  confirmDialog({
    title: 'Delete node ' + node.name + '?',
    message: (isControl
      ? 'This is a control plane node. Deleting it can break the whole cluster.\n\n'
      : '')
      + 'The node is removed from the cluster and its pods are scheduled elsewhere. The machine itself is not touched: if k3s still runs on it, it joins again. To remove it for good, run /usr/local/bin/k3s-agent-uninstall.sh on that machine.',
    confirmLabel: 'Delete node',
    preview: previewBlock('delete-node', { name: node.name }),
    onConfirm: () => api('DELETE', '/api/nodes/' + encodeURIComponent(node.name)),
  });
}

// The form to join a machine to the cluster: either a command to paste on the
// worker, or (only when reachable over TCP from this server) an SSH join.
function addWorkerDialog(status) {
  const f = {
    server: h('input', { class: 'input', value: status.public_domain || browserDomain() || status.control_plane_ip || '' }),
    ip: h('input', { class: 'input', placeholder: '192.168.4.29', required: '', autocomplete: 'off' }),
    externalIP: h('input', { class: 'input', placeholder: 'Leave empty if behind NAT', autocomplete: 'off' }),
    name: h('input', { class: 'input', placeholder: 'node-1 (optional)', autocomplete: 'off' }),
    version: h('input', { class: 'input mono', value: k3sVersionTag(status.version) || status.default_version || '' }),
    lxc: h('input', { type: 'checkbox', checked: '' }),
    authPassword: h('input', { class: 'input', type: 'password', autocomplete: 'current-password', required: '' }),
    user: h('input', { class: 'input', value: 'root' }),
    port: h('input', { class: 'input', type: 'number', value: '22', min: '1', max: '65535' }),
    password: h('input', { class: 'input', type: 'password', autocomplete: 'off' }),
    key: h('textarea', { class: 'input', rows: '3', placeholder: '-----BEGIN OPENSSH PRIVATE KEY-----' }),
    sudoPassword: h('input', { class: 'input', type: 'password', autocomplete: 'off' }),
  };
  const worker = () => ({
    control_plane_ip: f.server.value.trim(),
    worker_ip: f.ip.value.trim(),
    external_ip: f.externalIP.value.trim(),
    node_name: f.name.value.trim(),
    version: f.version.value.trim(),
    lxc: f.lxc.checked,
  });

  const natHint = h('p', { class: 'sub' });
  const updateNatHint = () => {
    natHint.textContent = f.externalIP.value.trim()
      ? 'Added as --node-external-ip so the control plane and other nodes can reach this worker directly.'
      : 'No public address — fine for a home or Proxmox worker behind NAT: it dials out over 6443/tcp and 51820/udp.';
  };
  updateNatHint();

  const sshStatus = h('p', { class: 'sub' });
  const sshButton = button('Join over SSH', 'btn', () => {
    if (!f.ip.value.trim()) { f.ip.focus(); return; }
    if (!f.password.value && !f.key.value) {
      messageDialog('Login needed', 'Give a password or a private key to log in to the worker.');
      return;
    }
    const body = {
      ...worker(),
      ssh_user: f.user.value.trim(), ssh_port: Number(f.port.value) || 22,
      ssh_password: f.password.value, ssh_private_key: f.key.value,
      sudo_password: f.sudoPassword.value,
    };
    sshButton.closest('dialog').close();
    runTask('Join ' + (body.external_ip || body.worker_ip), '/api/workers/ssh-join', body);
  });

  const sudoField = field('Sudo password (optional)', f.sudoPassword, 'Leave empty to reuse the SSH password (or if passwordless sudo is enabled).');
  const syncSudoField = () => {
    const u = f.user.value.trim();
    sudoField.hidden = !u || u === 'root';
  };
  f.user.addEventListener('input', syncSudoField);
  syncSudoField();

  const sshGroup = h('div', { class: 'dialog-group', hidden: '' },
    h('h3', {}, 'Or join over SSH'),
    h('p', { class: 'sub' }, 'This dashboard logs in to the worker and runs the same command (using sudo automatically when User is not root). The password is used once and not stored. The worker\'s SSH host key is recorded on first connection and checked on later connections.'),
    h('div', { class: 'row' }, field('User', f.user), field('Port', f.port)),
    field('SSH password', f.password),
    field('Or a private key', f.key),
    sudoField,
    h('div', { class: 'manifest-actions' }, sshButton));

  // Only offer SSH join when this server can actually reach the worker's SSH port.
  let probeSeq = 0;
  let probeTimer = null;
  const checkReachable = async () => {
    const target = f.externalIP.value.trim() || f.ip.value.trim();
    const port = Number(f.port.value) || 22;
    if (!/^\d+\.\d+\.\d+\.\d+$/.test(target) && !target.includes(':')) {
      sshGroup.hidden = true;
      sshStatus.textContent = '';
      return;
    }
    const seq = ++probeSeq;
    sshGroup.hidden = true;
    sshStatus.textContent = 'Checking whether this server can reach SSH on ' + target + ':' + port + '…';
    const r = await api('GET', '/api/workers/reachable?host=' + encodeURIComponent(target) + '&port=' + encodeURIComponent(String(port)));
    if (seq !== probeSeq) return;
    if (r.ok && r.data.reachable) {
      sshGroup.hidden = false;
      sshStatus.textContent = '';
    } else {
      sshGroup.hidden = true;
      sshStatus.textContent = 'Cannot reach ' + target + ':' + port + ' from this server (behind NAT or a firewall). Use Show join command below and paste it on the worker.';
    }
  };
  const scheduleProbe = () => {
    clearTimeout(probeTimer);
    probeTimer = setTimeout(checkReachable, 400);
  };
  f.ip.addEventListener('input', scheduleProbe);
  f.externalIP.addEventListener('input', () => { updateNatHint(); scheduleProbe(); });
  f.port.addEventListener('change', checkReachable);

  openDialog({
    title: 'Add worker node',
    wide: true,
    body: [
      h('p', { class: 'sub' }, 'The worker must be a Linux machine that can reach the control plane on 6443/tcp (and 51820/udp for WireGuard). It needs no k3s yet.'),
      h('div', { class: 'row' },
        field('Worker address', f.ip, 'The worker\'s LAN or node IP (--node-ip).'),
        field('Public address (optional)', f.externalIP, 'Only if the worker has its own public IP.')),
      natHint,
      h('div', { class: 'row' },
        field('Node name', f.name),
        field('Control plane address', f.server, 'Domain or IP the worker uses to reach this server.')),
      field('k3s version', f.version, 'Use the same version as the server.'),
      check(f.lxc, 'The worker is a Proxmox container (adds KubeletInUserNamespace and /dev/kmsg)'),
      field('Your dashboard password', f.authPassword, 'Enter your password again to include the cluster join token in the command.'),
      sshStatus,
      sshGroup,
    ],
    submitLabel: 'Show join command',
    onSubmit: async () => {
      const result = await api('POST', '/api/workers/script', { ...worker(), password: f.authPassword.value });
      f.authPassword.value = '';
      if (!result.ok) return result.data.error;
      return [
        h('p', {}, 'Run this on ' + f.ip.value.trim() + ' as root:'),
        codeBlock(result.data.script),
        !f.externalIP.value.trim()
          ? h('p', { class: 'sub' }, 'No public address was given: this worker is behind NAT and will dial out to the control plane over 6443/tcp and 51820/udp.')
          : null,
        h('p', { class: 'sub' }, 'The command contains the cluster token. Do not share it.'),
      ].filter(Boolean);
    },
  });
}

// ------------------------------------------------------------- Workloads

async function loadWorkloads() {
  const [workloads, namespaces] = await Promise.all([
    fetchJSON('/api/workloads?namespace=' + encodeURIComponent(nsFilter)),
    fetchJSON('/api/namespaces'),
  ]);
  return { workloads, namespaces };
}

function renderWorkloads(d) {
  const deploy = canOperate() ? h('a', { class: 'btn btn-primary', href: '#/deploy' }, icon(ICON_DEPLOY), 'Deploy') : null;
  const head = pageHead('Workloads', 'Deployments, StatefulSets, DaemonSets, Jobs and CronJobs.', deploy);
  const hand = byHand([d.workloads], ['kubectl get deploy,sts,ds,jobs,cronjobs -A', 'kubectl rollout status deployment/<name> -n <ns>',
    'kubectl create job --from=cronjob/<name> -n <ns>', 'kubectl set image deployment/<name> <container>=<image> -n <ns>']);
  if (d.workloads.error) return [head, hand, listNotice(d.workloads)];
  const workloads = d.workloads.items;

  const readyCell = (w) => {
    if (w.kind === 'job') {
      const st = w.job_status || 'Running';
      const kind = st === 'Complete' ? 'ok' : (st === 'Failed' ? 'bad' : 'warn');
      return h('td', {},
        h('div', {}, dot(kind), h('span', { class: 'num' }, w.ready + ' / ' + w.desired)),
        h('div', { class: 'sub' }, st + (w.failed ? ' · ' + w.failed + ' failed' : '')));
    }
    if (w.kind === 'cronjob') {
      const last = w.last_schedule ? 'last ' + ageOf(w.last_schedule) : 'never run';
      return h('td', {},
        h('div', {}, dot(w.suspend ? 'off' : 'ok'), h('span', { class: 'mono' }, w.schedule || '—')),
        h('div', { class: 'sub' }, (w.suspend ? 'suspended · ' : '') + last + (w.active ? ' · ' + w.active + ' active' : '')));
    }
    return h('td', {}, dot(w.ready === w.desired ? 'ok' : (w.ready === 0 ? 'bad' : 'warn')), h('span', { class: 'num' }, w.ready + ' / ' + w.desired));
  };

  const rows = workloads.map((w) => h('tr', {},
    h('td', {}, h('div', {}, h('span', { class: 'name' }, w.name), ' ', tag(w.kind)), h('div', { class: 'sub' }, w.namespace)),
    readyCell(w),
    h('td', { class: 'col-hide mono wrap' }, w.images.join(', ')),
    h('td', { class: 'sub num col-hide' }, ageOf(w.created)),
    h('td', { class: 'col-act' }, rowMenu(workloadMenu(w)))));

  return [
    head,
    hand,
    h('div', { class: 'toolbar' },
      namespaceSelect(d.namespaces.items || []),
      h('span', { class: 'pill' }, count(workloads.length, 'workload'))),
    workloads.length === 0 ? emptyText('No workloads here. Deploy one.') : h('table', {},
      h('thead', {}, h('tr', {}, th('Workload'), th('Ready / Schedule'), th('Image', 'col-hide'), th('Age', 'col-hide'), th('Action', 'col-act'))),
      h('tbody', {}, rows)),
  ];
}

function workloadMenu(w) {
  const url = '/api/workloads/' + encodeURIComponent(w.namespace) + '/' + w.kind + '/' + encodeURIComponent(w.name);
  const items = [
    { label: 'Details', run: () => describeDialog(w.kind + ' ' + w.name, url + '/describe') },
  ];
  if (w.kind === 'cronjob') {
    if (canOperate()) {
      items.push(
        { label: 'Trigger run…', run: () => triggerCronJobDialog(w, url) },
        { label: 'Delete…', danger: true, run: () => deleteWorkloadDialog(w, url) });
    }
    return items;
  }
  if (w.kind === 'job') {
    if (canOperate()) {
      items.push({ label: 'Delete…', danger: true, run: () => deleteWorkloadDialog(w, url) });
    }
    return items;
  }
  items.push({ label: 'History', run: () => describeDialog('History of ' + w.name, url + '/history') });
  if (canOperate()) {
    if (w.scalable) items.push({ label: 'Scale…', run: () => scaleDialog(w, url) });
    items.push(
      { label: 'Restart…', run: () => restartDialog(w, url) },
      { label: 'Change image…', run: () => imageDialog(w, url) },
      { label: 'Undo last change…', run: () => undoDialog(w, url) },
      { label: 'Delete…', danger: true, run: () => deleteWorkloadDialog(w, url) });
  }
  return items;
}

function triggerCronJobDialog(w, url) {
  confirmDialog({
    title: 'Run CronJob ' + w.name + ' now?',
    message: 'Creates an immediate one-off Job from this CronJob in namespace ' + w.namespace + '.',
    confirmLabel: 'Trigger run',
    danger: false,
    preview: previewBlock('trigger-cronjob', w),
    onConfirm: () => api('POST', url + '/trigger'),
  });
}

// The "Will run" block of a dialog whose command depends on what is typed: it is
// drawn again on every change.
function livePreview(action, target, inputs) {
  const box = h('div');
  const draw = () => box.replaceChildren(previewBlock(action, target()) || '');
  for (const input of inputs) input.addEventListener('input', draw);
  draw();
  return box;
}

function scaleDialog(w, url) {
  const replicas = h('input', { class: 'input', type: 'number', min: '0', max: '100', value: String(w.desired), required: '' });
  openDialog({
    title: 'Scale ' + w.name,
    body: [
      field('Replicas', replicas, 'How many pods should run. 0 stops the workload without deleting it.'),
      livePreview('scale', () => ({ ...w, replicas: replicas.value }), [replicas]),
    ],
    submitLabel: 'Scale',
    onSubmit: async () => {
      const result = await api('POST', url + '/scale', { replicas: Number(replicas.value) });
      return result.ok ? resultNodes(result) : result.data.error;
    },
  });
}

function restartDialog(w, url) {
  confirmDialog({
    title: 'Restart ' + w.name + '?',
    message: 'The pods are replaced one by one, so the service keeps answering while it happens.',
    confirmLabel: 'Restart',
    danger: false,
    preview: previewBlock('restart', w),
    onConfirm: () => api('POST', url + '/restart'),
  });
}

// Change image is how a new version is shipped by hand: Kubernetes replaces the
// pods one by one with the new image, and History then has one more revision.
function imageDialog(w, url) {
  const container = h('select', { class: 'input' }, w.containers.map((c) => h('option', { value: c }, c)));
  const image = h('input', { class: 'input mono', required: '', autocomplete: 'off', value: w.images[0] || '' });
  container.addEventListener('change', () => {
    image.value = w.images[w.containers.indexOf(container.value)] || '';
    image.dispatchEvent(new Event('input'));
  });
  openDialog({
    title: 'Change the image of ' + w.name,
    body: [
      w.containers.length > 1 ? field('Container', container) : null,
      field('New image', image, 'For example nginx:1.27-alpine, or your image with another commit SHA as its tag.'),
      livePreview('image', () => ({ ...w, container: container.value, image: image.value.trim() }), [image, container]),
      h('p', { class: 'sub' }, 'If the new pods do not become ready, the old ones keep running. Undo goes back.'),
    ],
    submitLabel: 'Change image',
    onSubmit: async () => {
      runTask('Change image of ' + w.name, url + '/image', { container: container.value, image: image.value.trim() });
      return null;
    },
  });
}

function undoDialog(w, url) {
  openDialog({
    title: 'Undo the last change of ' + w.name + '?',
    body: [
      h('p', {}, 'The ' + w.kind + ' goes back to its previous revision (see History), and its pods are replaced one by one.'),
      previewBlock('undo', w),
    ],
    submitLabel: 'Undo',
    onSubmit: async () => {
      runTask('Undo ' + w.name, url + '/undo');
      return null;
    },
  });
}

function deleteWorkloadDialog(w, url) {
  confirmDialog({
    title: 'Delete ' + w.kind + ' ' + w.name + '?',
    message: 'The ' + w.kind + ' and its pods in namespace ' + w.namespace + ' are deleted.'
      + (w.kind === 'deployment'
        ? ' The service, ingress and Traefik objects that the Deploy page created for it (' + w.name + '-svc, -ingress, -retry, -transport) are deleted too. A volume claim (' + w.name + '-data) is kept, with its data: delete it on the Storage page.'
        : ''),
    confirmLabel: 'Delete',
    preview: previewBlock('delete-workload', w),
    onConfirm: () => api('DELETE', url),
  });
}

// ------------------------------------------------------------------ Pods

async function loadPods() {
  const [pods, nodes, namespaces] = await Promise.all([
    fetchJSON('/api/pods?namespace=' + encodeURIComponent(nsFilter)),
    fetchJSON('/api/nodes'),
    fetchJSON('/api/namespaces'),
  ]);
  return { pods, nodes, namespaces };
}

function renderPods(d) {
  const head = pageHead('Pods', 'The containers that run your workloads. Open the logs to see what a pod prints.');
  const hand = byHand([d.pods], ['kubectl get pods -A -o wide', 'kubectl logs <pod> -n <ns> --previous',
    'kubectl describe pod <pod> -n <ns>', 'kubectl exec -it <pod> -n <ns> -- sh']);
  if (d.pods.error) return [head, hand, listNotice(d.pods)];
  const pods = d.pods.items;
  const nodeIP = {};
  for (const n of d.nodes.items || []) nodeIP[n.name] = n.internal_ip;

  const rows = pods.map((p) => {
    // A pod with a hostPort is reachable on its node's address: offer the link.
    const open = p.status === 'Running' && nodeIP[p.node]
      ? p.host_ports.map((port) => {
        const addr = hostPort(nodeIP[p.node], port);
        return h('a', { href: 'http://' + addr, target: '_blank', rel: 'noopener' }, addr);
      })
      : [];
    return h('tr', {},
      h('td', {}, h('div', { class: 'name' }, p.name), h('div', { class: 'sub' }, p.namespace)),
      h('td', {}, dot(podState(p)), p.status),
      h('td', { class: 'num' }, p.ready),
      h('td', { class: 'num col-hide' }, String(p.restarts)),
      h('td', { class: 'col-hide' }, h('div', {}, p.node || '—'), h('div', { class: 'sub num' }, p.ip || ''), open.length ? h('div', {}, open) : null),
      h('td', { class: 'col-hide sub num' }, p.cpu ? p.cpu + ' · ' + p.memory : '—'),
      h('td', { class: 'sub num col-hide' }, ageOf(p.created)),
      h('td', { class: 'col-act' },
        iconButton('Logs', ICON_LOGS, 'btn btn-small', () => logsDialog(p)),
        rowMenu([
          { label: 'Details', run: () => describeDialog('Pod ' + p.name, podURL(p) + '/describe') },
          ...(canOperate() ? [
            { label: 'Shell…', run: () => shellDialog(p) },
            { label: 'Run a command…', run: () => execDialog(p) },
            { label: 'Delete…', danger: true, run: () => deletePodDialog(p) },
          ] : []),
        ])));
  });

  return [
    head,
    hand,
    h('div', { class: 'toolbar' },
      namespaceSelect(d.namespaces.items || []),
      h('span', { class: 'pill' }, count(pods.length, 'pod') + ' · ' + pods.filter((p) => podState(p) === 'ok').length + ' healthy')),
    pods.length === 0 ? emptyText('No pods here.') : h('table', {},
      h('thead', {}, h('tr', {}, th('Pod'), th('Status'), th('Ready'), th('Restarts', 'col-hide'), th('Node', 'col-hide'), th('CPU · RAM', 'col-hide'), th('Age', 'col-hide'), th('Action', 'col-act'))),
      h('tbody', {}, rows)),
  ];
}

function podURL(pod) {
  return '/api/pods/' + encodeURIComponent(pod.namespace) + '/' + encodeURIComponent(pod.name);
}

function logsDialog(pod) {
  const container = h('select', { class: 'input input-small', 'aria-label': 'Container', hidden: pod.containers.length > 1 ? null : '' },
    pod.containers.map((c) => h('option', { value: c }, c)));
  const tail = h('select', { class: 'input input-small', 'aria-label': 'Lines' },
    [100, 500, 2000].map((n) => h('option', { value: String(n) }, 'Last ' + n + ' lines')));
  const previous = h('input', { type: 'checkbox' });
  const follow = h('input', { type: 'checkbox', checked: '' });
  const autoScroll = h('input', { type: 'checkbox', checked: '' });
  const pauseBtn = button('Pause', 'btn btn-small', () => togglePause());
  const statusEl = h('span', { class: 'sub' });
  const ran = h('div');
  const log = h('pre', { class: 'log' });

  let controller = null;
  let paused = false;
  let lines = [];
  let pending = [];
  const MAX_LINES = 5000;

  const updatePauseLabel = () => {
    pauseBtn.textContent = paused
      ? 'Resume' + (pending.length ? ' (' + pending.length + ')' : '')
      : 'Pause';
  };

  const renderLines = () => {
    log.textContent = lines.length ? lines.join('\n') : '(waiting for log output…)';
    if (autoScroll.checked) log.scrollTop = log.scrollHeight;
  };

  const appendLine = (line) => {
    if (paused) {
      pending.push(line);
      if (pending.length > MAX_LINES) pending.shift();
      updatePauseLabel();
      return;
    }
    lines.push(line);
    if (lines.length > MAX_LINES) lines.shift();
    renderLines();
  };

  const togglePause = () => {
    paused = !paused;
    if (!paused && pending.length > 0) {
      lines = lines.concat(pending).slice(-MAX_LINES);
      pending = [];
      renderLines();
    }
    updatePauseLabel();
    statusEl.textContent = paused ? 'Paused' : (controller ? 'Streaming…' : 'Stopped');
  };

  const stopStream = () => {
    if (controller) {
      controller.abort();
      controller = null;
    }
  };

  const load = async () => {
    stopStream();
    paused = false;
    lines = [];
    pending = [];
    updatePauseLabel();

    if (previous.checked) {
      follow.checked = false;
      follow.disabled = true;
    } else {
      follow.disabled = false;
    }

    if (!follow.checked) {
      pauseBtn.hidden = true;
      statusEl.textContent = '';
      log.textContent = 'Loading…';
      const query = new URLSearchParams({ container: container.value, tail: tail.value, previous: previous.checked ? 'true' : 'false' });
      const result = await api('GET', podURL(pod) + '/logs?' + query);
      ran.replaceChildren(ranBlock(result) || '');
      log.textContent = result.ok ? (result.data.output || '(the log is empty)') : result.data.error;
      if (autoScroll.checked) log.scrollTop = log.scrollHeight;
      return;
    }

    pauseBtn.hidden = false;
    log.textContent = '';
    const args = ['kubectl logs ' + pod.name + ' -n ' + pod.namespace + ' --tail=' + tail.value + (container.value ? ' -c ' + container.value : '') + ' -f'];
    ran.replaceChildren(commandsBlock('Ran', args) || '');

    const mine = new AbortController();
    controller = mine;
    statusEl.textContent = 'Streaming…';

    const result = await streamTask(podURL(pod) + '/logs/stream', {
      container: container.value,
      tail: Number(tail.value) || 200,
      follow: true,
      previous: false,
    }, (line) => {
      if (controller !== mine) return;
      if (line.startsWith('$ ')) return;
      appendLine(line);
    }, mine.signal);

    if (controller !== mine) return;
    controller = null;
    if (!result.aborted) {
      statusEl.textContent = result.ok ? 'Stream ended.' : result.error;
      if (lines.length === 0 && !result.ok) {
        log.textContent = result.error;
      } else if (lines.length === 0) {
        log.textContent = '(the log is empty)';
      }
    }
  };

  container.addEventListener('change', load);
  tail.addEventListener('change', load);
  previous.addEventListener('change', load);
  follow.addEventListener('change', load);

  openDialog({
    title: 'Logs of ' + pod.name,
    wide: true,
    body: [
      h('div', { class: 'log-controls' },
        container, tail,
        check(follow, 'Follow live'),
        check(previous, 'Before the last restart'),
        check(autoScroll, 'Auto-scroll'),
        pauseBtn,
        iconButton('Restart', ICON_REFRESH, 'btn btn-small', load),
        statusEl),
      ran,
      log,
    ],
    submitLabel: 'Close',
    cancelLabel: null,
    onClose: stopStream,
    onSubmit: async () => null,
  });
  load();
}

function shellDialog(pod) {
  const several = pod.containers.length > 1;
  const container = h('select', { class: 'input input-small', 'aria-label': 'Container', hidden: several ? null : '' },
    pod.containers.map((c) => h('option', { value: c }, c)));
  const statusEl = h('span', { class: 'sub' }, 'Connecting…');
  const reconnect = button('Reconnect', 'btn btn-small', () => connect());
  reconnect.hidden = true;
  const termBox = h('div', { class: 'pod-terminal' });
  const cmdPreview = h('div');

  const updateCmd = () => {
    const c = several ? container.value : '';
    cmdPreview.replaceChildren(commandsBlock('By hand', [
      'kubectl exec -it ' + pod.name + ' -n ' + pod.namespace + (c ? ' -c ' + c : '') + ' -- sh',
    ]) || '');
  };
  updateCmd();

  let term = null;
  let fit = null;
  let observer = null;
  let ws = null;
  let disposed = false;

  const closeWS = () => {
    if (ws) {
      ws.onclose = null;
      ws.onmessage = null;
      ws.close(1000);
      ws = null;
    }
  };

  const connect = () => {
    closeWS();
    if (disposed || !term) return;
    reconnect.hidden = true;
    statusEl.textContent = 'Connecting…';
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const qs = new URLSearchParams({
      cols: String(term.cols || 80),
      rows: String(term.rows || 24),
    });
    if (several && container.value) qs.set('container', container.value);
    const sock = new WebSocket(proto + '//' + location.host + podURL(pod) + '/shell?' + qs);
    sock.binaryType = 'arraybuffer';
    ws = sock;

    sock.onopen = () => {
      if (ws !== sock || disposed) return;
      statusEl.textContent = 'Connected';
      term.focus();
    };
    sock.onmessage = (event) => {
      if (ws !== sock || disposed) return;
      if (event.data instanceof ArrayBuffer) term.write(new Uint8Array(event.data));
    };
    sock.onclose = (event) => {
      if (ws !== sock || disposed) return;
      const reason = event.reason ? ': ' + event.reason : '';
      term.write('\r\n[session closed' + reason + ']\r\n');
      statusEl.textContent = 'Disconnected';
      reconnect.hidden = false;
    };
  };

  container.addEventListener('change', () => {
    updateCmd();
    if (term) term.clear();
    connect();
  });

  openDialog({
    title: 'Shell in ' + pod.name,
    wide: true,
    body: [
      h('div', { class: 'log-controls' }, container, statusEl, reconnect),
      termBox,
      cmdPreview,
    ],
    submitLabel: 'Close',
    cancelLabel: null,
    onClose: () => {
      disposed = true;
      if (observer) observer.disconnect();
      closeWS();
      if (term) term.dispose();
    },
    onSubmit: async () => null,
  });

  queueMicrotask(() => {
    if (disposed) return;
    if (!window.Terminal || !window.FitAddon) {
      termBox.replaceChildren(h('div', { class: 'notice' }, 'xterm.js assets are missing.'));
      statusEl.textContent = 'Unavailable';
      return;
    }
    const style = getComputedStyle(document.documentElement);
    term = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      fontFamily: style.getPropertyValue('--mono'),
      scrollback: 5000,
      theme: { background: style.getPropertyValue('--terminal-bg').trim() },
    });
    fit = new FitAddon.FitAddon();
    term.loadAddon(fit);
    term.open(termBox);
    fit.fit();

    const encoder = new TextEncoder();
    const live = () => ws !== null && ws.readyState === WebSocket.OPEN;
    term.onData((data) => { if (live()) ws.send(encoder.encode(data)); });
    term.onBinary((data) => { if (live()) ws.send(Uint8Array.from(data, (c) => c.charCodeAt(0))); });
    term.onResize(({ cols, rows }) => { if (live()) ws.send(JSON.stringify({ type: 'resize', cols, rows })); });

    observer = new ResizeObserver(() => { if (fit && !disposed) fit.fit(); });
    observer.observe(termBox);
    connect();
  });
}

// One command inside the pod, like `kubectl exec ... -- <command>`, without an
// interactive shell. The presets are the checks of the roadmap's day 26: does DNS
// work inside the cluster, does a Service answer, which variables did the pod get.
function execDialog(pod) {
  const several = pod.containers.length > 1;
  const container = h('select', { class: 'input' }, pod.containers.map((c) => h('option', { value: c }, c)));
  const command = h('input', { class: 'input mono', required: '', autocomplete: 'off', placeholder: 'nslookup kubernetes.default' });
  const output = h('div');
  const presets = [
    ['DNS', 'nslookup kubernetes.default'],
    ['A Service', 'wget -qO- http://<service>.<namespace>:<port>'],
    ['Variables', 'env'],
    ['Files', 'ls -la /'],
  ];
  const presetButtons = presets.map(([label, text]) => button(label, 'btn btn-small', () => {
    command.value = text;
    command.dispatchEvent(new Event('input'));
    command.focus();
  }));
  const target = () => ({ namespace: pod.namespace, name: pod.name, container: several ? container.value : '', command: command.value.trim() });

  openDialog({
    title: 'Run a command in ' + pod.name,
    wide: true,
    body: [
      several ? field('Container', container) : null,
      field('Command', command, 'No shell or pipes here; use single or double quotes for arguments with spaces (for example sh -c "echo a b").'),
      h('div', { class: 'manifest-actions' }, presetButtons),
      livePreview('exec', target, [command, container]),
      output,
    ],
    submitLabel: 'Run',
    cancelLabel: 'Close',
    // The answer is shown under the form and the dialog stays open, so the next
    // command can be tried at once (see keepOpen in openDialog).
    keepOpen: true,
    onSubmit: async () => {
      const t = target();
      const result = await api('POST', podURL(pod) + '/exec', { container: t.container, command: t.command });
      if (!result.ok) return result.data.error;
      output.replaceChildren(
        ranBlock(result) || '',
        h('div', { class: 'log-status ' + (result.data.exit_code === 0 ? 'sub' : 'danger') }, 'Exit code ' + result.data.exit_code),
        h('pre', { class: 'log log-short' }, result.data.output || '(no output)'));
      return null;
    },
  });
}

function deletePodDialog(pod) {
  confirmDialog({
    title: 'Delete pod ' + pod.name + '?',
    message: 'If a Deployment or StatefulSet owns this pod, a new one is started in its place. Otherwise it is gone for good.',
    confirmLabel: 'Delete pod',
    preview: previewBlock('delete-pod', pod),
    onConfirm: () => api('DELETE', podURL(pod)),
  });
}

// --------------------------------------------------------------- Network

async function loadNetwork() {
  const q = '?namespace=' + encodeURIComponent(nsFilter);
  const [services, ingresses, namespaces] = await Promise.all([
    fetchJSON('/api/services' + q), fetchJSON('/api/ingresses' + q), fetchJSON('/api/namespaces'),
  ]);
  return { services, ingresses, namespaces };
}

function renderNetwork(d) {
  const head = pageHead('Network', 'How traffic reaches your pods: Services give them a stable address, Ingresses route domain names to Services.');
  const hand = byHand([d.services, d.ingresses], ['kubectl get endpoints -n <ns>',
    'kubectl describe svc <service> -n <ns>', 'kubectl port-forward svc/<service> 8080:80 -n <ns>']);
  if (d.services.error) return [head, hand, listNotice(d.services)];
  const services = d.services.items;
  const ingresses = d.ingresses.items || [];

  return [
    head,
    hand,
    h('div', { class: 'toolbar' }, namespaceSelect(d.namespaces.items || [])),
    sectionHead('Services', 'A port such as 80:30080/TCP means: port 80 inside the cluster, port 30080 on every node. A Service that answers nothing often has a selector that matches no pod: kubectl get endpoints shows it.'),
    services.length === 0 ? emptyText('No services here.') : h('table', {},
      h('thead', {}, h('tr', {}, th('Service'), th('Type'), th('Cluster IP', 'col-hide'), th('External'), th('Ports'), th('Age', 'col-hide'))),
      h('tbody', {}, services.map((s) => h('tr', {},
        h('td', {}, h('div', { class: 'name' }, s.name), h('div', { class: 'sub' }, s.namespace)),
        h('td', {}, tag(s.type)),
        h('td', { class: 'col-hide num' }, s.cluster_ip),
        h('td', { class: 'num' }, s.external.length ? s.external.join(', ') : h('span', { class: 'sub' }, '—')),
        h('td', { class: 'num' }, s.ports.join(', ')),
        h('td', { class: 'sub num col-hide' }, ageOf(s.created)))))),
    sectionHead('Ingresses', 'Needs Traefik (or another ingress controller) to be on. See Cluster.'),
    ingresses.length === 0 ? emptyText('No ingresses here.') : h('table', {},
      h('thead', {}, h('tr', {}, th('Ingress'), th('Hosts'), th('Address'), th('Age', 'col-hide'))),
      h('tbody', {}, ingresses.map((i) => h('tr', {},
        h('td', {}, h('div', { class: 'name' }, i.name), h('div', { class: 'sub' }, i.namespace + (i.class ? ' · ' + i.class : ''))),
        h('td', {}, i.hosts.length ? i.hosts.join(', ') : h('span', { class: 'sub' }, '—')),
        h('td', { class: 'num' }, i.addresses.length ? i.addresses.join(', ') : h('span', { class: 'sub' }, '—')),
        h('td', { class: 'sub num col-hide' }, ageOf(i.created)))))),
  ];
}

// ---------------------------------------------------------------- Config

async function loadConfig() {
  const q = '?namespace=' + encodeURIComponent(nsFilter);
  const [configmaps, secrets, namespaces] = await Promise.all([
    fetchJSON('/api/configmaps' + q), fetchJSON('/api/secrets' + q), fetchJSON('/api/namespaces'),
  ]);
  return { configmaps, secrets, namespaces };
}

function renderConfig(d) {
  const namespaces = d.namespaces.items || [];
  const head = pageHead('Config', 'ConfigMaps and Secrets: the settings a pod gets as environment variables or files, kept out of the image.',
    canOperate() ? button('New Secret', 'btn', () => newConfigDialog('secret', namespaces)) : null,
    canOperate() ? iconButton('New ConfigMap', ICON_PLUS, 'btn btn-primary', () => newConfigDialog('configmap', namespaces)) : null);
  const hand = byHand([d.configmaps, d.secrets], ['kubectl describe configmap <name> -n <ns>',
    "kubectl get secret <name> -n <ns> -o jsonpath='{.data.<key>}' | base64 -d"]);
  if (d.configmaps.error) return [head, hand, listNotice(d.configmaps)];
  const maps = d.configmaps.items;
  const secrets = d.secrets.items || [];

  return [
    head,
    hand,
    h('div', { class: 'toolbar' }, namespaceSelect(namespaces)),
    sectionHead('ConfigMaps', 'Plain settings. Use one in a pod with envFrom (the Deploy page can add it).'),
    maps.length === 0 ? emptyText('No ConfigMaps here.') : h('table', {},
      h('thead', {}, h('tr', {}, th('ConfigMap'), th('Keys'), th('Age', 'col-hide'), th('Action', 'col-act'))),
      h('tbody', {}, maps.map((c) => h('tr', {},
        h('td', {}, h('div', { class: 'name' }, c.name), h('div', { class: 'sub' }, c.namespace)),
        h('td', { class: 'mono wrap' }, c.keys.length ? c.keys.join(', ') : h('span', { class: 'sub' }, '—')),
        h('td', { class: 'sub num col-hide' }, ageOf(c.created)),
        h('td', { class: 'col-act' },
          button('View', 'btn btn-small', () => viewConfigMap(c)),
          canOperate() ? iconOnly('Delete ' + c.name, ICON_DELETE, () => deleteConfigDialog('configmap', c), 'danger-text') : null))))),
    sectionHead('Secrets', 'Passwords and keys. Their values are never sent to this page: only the names of their keys.'),
    secrets.length === 0 ? emptyText('No Secrets here.') : h('table', {},
      h('thead', {}, h('tr', {}, th('Secret'), th('Type', 'col-hide'), th('Keys'), th('Age', 'col-hide'), th('Action', 'col-act'))),
      h('tbody', {}, secrets.map((s) => h('tr', {},
        h('td', {}, h('div', { class: 'name' }, s.name), h('div', { class: 'sub' }, s.namespace)),
        h('td', { class: 'col-hide' }, tag(s.type)),
        h('td', { class: 'mono wrap' }, s.keys.length ? s.keys.join(', ') : h('span', { class: 'sub' }, '—')),
        h('td', { class: 'sub num col-hide' }, ageOf(s.created)),
        h('td', { class: 'col-act' }, canOperate() ? iconOnly('Delete ' + s.name, ICON_DELETE, () => deleteConfigDialog('secret', s), 'danger-text') : null))))),
  ];
}

async function viewConfigMap(c) {
  const result = await api('GET', '/api/configmaps/' + encodeURIComponent(c.namespace) + '/' + encodeURIComponent(c.name));
  if (!result.ok) {
    resultDialog('ConfigMap ' + c.name, result);
    return;
  }
  const data = result.data.data;
  const text = Object.keys(data).sort().map((key) => key + '=' + data[key]).join('\n') || '(no keys)';
  textDialog('ConfigMap ' + c.name, text, result.data.commands);
}

// "KEY=value" on each line, as in an .env file, into an object. An empty line is
// skipped; a line without "=" is an error, named by its number.
function parseKeyValues(text) {
  const data = {};
  const lines = text.split('\n');
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line) continue;
    const at = line.indexOf('=');
    if (at < 1) return { error: 'Line ' + (i + 1) + ' has no "KEY=value".' };
    data[line.slice(0, at).trim()] = line.slice(at + 1);
  }
  if (Object.keys(data).length === 0) return { error: 'Add at least one KEY=value line.' };
  return { data };
}

// shellQuote quotes an argument the way the server's commandLine does
// (internal/k3s/kubectl.go), so the preview reads the same as the "Ran" block.
function shellQuote(arg) {
  return /^[A-Za-z0-9_./:=,@%+^-]+$/.test(arg) ? arg : "'" + arg.replace(/'/g, "'\\''") + "'";
}

function newConfigDialog(kind, namespaces) {
  const isSecret = kind === 'secret';
  const ns = h('select', { class: 'input' }, namespaces.map((n) => h('option', { value: n.name }, n.name)));
  ns.value = nsFilter !== 'all' && namespaces.some((n) => n.name === nsFilter) ? nsFilter : 'default';
  const name = h('input', { class: 'input mono', required: '', autocomplete: 'off', placeholder: isSecret ? 'db-credentials' : 'app-config' });
  const values = h('textarea', { class: 'input', rows: '6', spellcheck: 'false', placeholder: isSecret ? 'DB_USER=app\nDB_PASSWORD=...' : 'APP_ENV=production\nDB_HOST=mariadb' });

  const preview = h('div');
  const draw = () => {
    const parsed = parseKeyValues(values.value);
    const keys = parsed.data ? Object.keys(parsed.data).sort() : ['KEY'];
    const literals = keys.map((key) => shellQuote('--from-literal=' + key + '=' + (isSecret || !parsed.data ? '<value>' : parsed.data[key])));
    const line = 'kubectl create ' + (isSecret ? 'secret generic ' : 'configmap ') + (name.value.trim() || '<name>') + ' -n ' + ns.value + ' ' + literals.join(' ');
    preview.replaceChildren(commandsBlock('Will run (the same as)', [line]));
  };
  for (const input of [ns, name, values]) input.addEventListener('input', draw);
  ns.addEventListener('change', draw);
  draw();

  openDialog({
    title: isSecret ? 'New Secret' : 'New ConfigMap',
    wide: true,
    body: [
      h('div', { class: 'row' }, field('Namespace', ns), field('Name', name)),
      field('Values', values, 'One KEY=value per line, like an .env file.'),
      preview,
      isSecret ? h('p', { class: 'sub' }, 'The dashboard sends the values to kubectl on its input, not as --from-literal arguments: arguments are visible to every user of the server while the command runs. The values are never shown again.') : null,
    ],
    submitLabel: 'Create',
    onSubmit: async () => {
      const parsed = parseKeyValues(values.value);
      if (parsed.error) return parsed.error;
      const result = await api('POST', isSecret ? '/api/secrets' : '/api/configmaps', { namespace: ns.value, name: name.value.trim(), data: parsed.data });
      return result.ok ? resultNodes(result) : result.data.error;
    },
  });
}

function deleteConfigDialog(kind, item) {
  const isSecret = kind === 'secret';
  confirmDialog({
    title: 'Delete ' + (isSecret ? 'Secret ' : 'ConfigMap ') + item.name + '?',
    message: 'Pods that use it keep the values they already have, but they cannot start again until it exists.',
    confirmLabel: 'Delete',
    preview: previewBlock(isSecret ? 'delete-secret' : 'delete-configmap', item),
    onConfirm: () => api('DELETE', '/api/' + (isSecret ? 'secrets/' : 'configmaps/') + encodeURIComponent(item.namespace) + '/' + encodeURIComponent(item.name)),
  });
}

// --------------------------------------------------------------- Storage

async function loadStorage() {
  const [storage, namespaces] = await Promise.all([
    fetchJSON('/api/storage?namespace=' + encodeURIComponent(nsFilter)), fetchJSON('/api/namespaces'),
  ]);
  return { storage, namespaces };
}

function renderStorage(d) {
  const head = pageHead('Storage', 'Data that outlives a pod. A PersistentVolumeClaim asks for space; k3s\'s local-path gives it a PersistentVolume, a folder on one node.');
  const hand = byHand([d.storage], ['kubectl describe pvc <claim> -n <ns>', 'kubectl get storageclass']);
  if (d.storage.error) return [head, hand, listNotice(d.storage)];
  const claims = d.storage.items.claims || [];
  const volumes = d.storage.items.volumes || [];
  const claimState = (s) => (s === 'Bound' ? 'ok' : s === 'Pending' ? 'warn' : 'bad');

  return [
    head,
    hand,
    h('div', { class: 'toolbar' }, namespaceSelect(d.namespaces.items || [])),
    sectionHead('Claims', 'Pending means no volume was given yet. With local-path that is normal until a pod uses the claim; otherwise check the storage class.'),
    claims.length === 0 ? emptyText('No claims here.') : h('table', {},
      h('thead', {}, h('tr', {}, th('Claim'), th('Status'), th('Size'), th('Class', 'col-hide'), th('Used by'), th('Age', 'col-hide'), th('Action', 'col-act'))),
      h('tbody', {}, claims.map((c) => h('tr', {},
        h('td', {}, h('div', { class: 'name' }, c.name), h('div', { class: 'sub' }, c.namespace)),
        h('td', {}, dot(claimState(c.status)), c.status, c.access_modes.length ? h('div', { class: 'sub' }, c.access_modes.join(', ')) : null),
        h('td', { class: 'num' }, c.size || '—'),
        h('td', { class: 'col-hide' }, c.storage_class || '—', c.volume ? h('div', { class: 'sub mono' }, c.volume) : null),
        h('td', {}, c.used_by.length ? c.used_by.join(', ') : h('span', { class: 'sub' }, 'no pod')),
        h('td', { class: 'sub num col-hide' }, ageOf(c.created)),
        h('td', { class: 'col-act' }, canOperate() ? iconOnly('Delete ' + c.name, ICON_DELETE, () => deleteClaimDialog(c), 'danger-text') : null))))),
    sectionHead('Volumes', 'Volumes belong to the whole cluster, not to a namespace. Reclaim policy Delete means the data goes when its claim is deleted.'),
    volumes.length === 0 ? emptyText('No volumes.') : h('table', {},
      h('thead', {}, h('tr', {}, th('Volume'), th('Status'), th('Size'), th('Claim'), th('Reclaim', 'col-hide'), th('Age', 'col-hide'))),
      h('tbody', {}, volumes.map((v) => h('tr', {},
        h('td', {}, h('div', { class: 'name mono' }, v.name), h('div', { class: 'sub' }, v.storage_class || '')),
        h('td', {}, dot(v.status === 'Bound' ? 'ok' : v.status === 'Available' ? 'off' : 'warn'), v.status),
        h('td', { class: 'num' }, v.size || '—'),
        h('td', {}, v.claim || h('span', { class: 'sub' }, '—')),
        h('td', { class: 'col-hide' }, v.reclaim_policy),
        h('td', { class: 'sub num col-hide' }, ageOf(v.created)))))),
  ];
}

function deleteClaimDialog(c) {
  confirmDialog({
    title: 'Delete claim ' + c.name + '?',
    message: (c.used_by.length ? 'It is used by ' + c.used_by.join(', ') + ': the claim is removed only when those pods are gone.\n\n' : '')
      + 'With local-path (reclaim policy Delete) the data on the node is deleted with it. This cannot be undone.',
    confirmLabel: 'Delete claim',
    preview: previewBlock('delete-pvc', c),
    onConfirm: () => api('DELETE', '/api/storage/' + encodeURIComponent(c.namespace) + '/' + encodeURIComponent(c.name)),
  });
}

// ------------------------------------------------------------ Namespaces

async function loadNamespaces() {
  return { namespaces: await fetchJSON('/api/namespaces') };
}

function renderNamespaces(d) {
  const add = canOperate() ? iconButton('New namespace', ICON_PLUS, 'btn btn-primary', newNamespaceDialog) : null;
  const head = pageHead('Namespaces', 'Namespaces separate the workloads of different projects inside one cluster.', add);
  const hand = byHand([d.namespaces], ['kubectl create namespace <name>', 'kubectl get all -n <name>']);
  if (d.namespaces.error) return [head, hand, listNotice(d.namespaces)];
  const namespaces = d.namespaces.items;

  return [
    head,
    hand,
    h('div', { class: 'toolbar' }, h('span', { class: 'pill' }, count(namespaces.length, 'namespace'))),
    h('table', {},
      h('thead', {}, h('tr', {}, th('Namespace'), th('Status'), th('Age', 'col-hide'), th('Action', 'col-act'))),
      h('tbody', {}, namespaces.map((n) => h('tr', {},
        h('td', {}, h('span', { class: 'name' }, n.name), n.system ? [' ', tag('System')] : null),
        h('td', {}, dot(n.status === 'Active' ? 'ok' : 'warn'), n.status),
        h('td', { class: 'sub num col-hide' }, ageOf(n.created)),
        h('td', { class: 'col-act' }, n.system || !canOperate() ? null : iconOnly('Delete ' + n.name, ICON_DELETE, () => deleteNamespaceDialog(n), 'danger-text')))))),
  ];
}

function newNamespaceDialog() {
  const name = h('input', { class: 'input', required: '', autocomplete: 'off', placeholder: 'my-project' });
  openDialog({
    title: 'New namespace',
    body: [
      field('Name', name, 'Lower-case letters, digits and "-".'),
      livePreview('create-namespace', () => ({ name: name.value.trim() || '<name>' }), [name]),
    ],
    submitLabel: 'Create',
    onSubmit: async () => {
      const result = await api('POST', '/api/namespaces', { name: name.value.trim() });
      return result.ok ? resultNodes(result) : result.data.error;
    },
  });
}

function deleteNamespaceDialog(n) {
  confirmDialog({
    title: 'Delete namespace ' + n.name + '?',
    message: 'Everything inside it is deleted with it: workloads, pods, services, secrets. This cannot be undone.',
    confirmLabel: 'Delete namespace',
    preview: previewBlock('delete-namespace', n),
    onConfirm: () => api('DELETE', '/api/namespaces/' + encodeURIComponent(n.name)),
  });
}

// ------------------------------------------------------------ Accounts

const ROLE_HELP = {
  viewer: 'Read-only access to cluster views, logs and history.',
  operator: 'Everything a viewer can do, plus daily cluster operations (scale, deploy, exec, cordon/drain).',
  admin: 'Full cluster and host control (install, upgrade, uninstall, credentials, node delete) and user management.',
};

// The words for the Action column of History. A k3s line ("POST /api/nodes/n1/cordon")
// has no entry on purpose: the kit shows the action as it is.
const ACTION_TEXT = {
  'login': 'Login',
  'logout': 'Logout',
  'unauthenticated': 'Request without a login',
  'self': 'Own account',
  'view': 'View',
  'operate': 'Operate',
  'cluster.admin': 'Run the cluster',
  'users.manage': 'Manage users',
  'settings.manage': 'Change settings',
  'user.create': 'Create user',
  'user.role': 'Change role',
  'user.password.reset': 'Reset password',
  'user.totp.reset': 'Reset authenticator',
  'user.disable': 'Disable user',
  'user.enable': 'Enable user',
  'password.change': 'Change own password',
  'sessions.revoke_others': 'Sign out other sessions',
  'totp.reset': 'Reset own authenticator',
  'totp.enable': 'Set up authenticator',
  'settings.links': 'Other dashboards changed',
};
const RESULT_CLASS = { ok: 'st-ok', refused: 'st-refused', failed: 'st-failed' };

// The Details cell of a History line. A k3s action's detail is the message, then
// one "$ command" line per command that ran; the commands are shown in the mono
// font so they stand apart from the message.
function detailCell(e) {
  const detail = e.detail || '';
  if (!detail.includes('\n') && !detail.startsWith('$ ')) return detail;
  return detail.split('\n').map((line) =>
    line.startsWith('$ ') ? h('div', { class: 'mono' }, line) : h('div', {}, line));
}

// The kit's pages call this to draw the current page again after a change.
function route() {
  if (!me) return;
  lastKey = null;
  refresh(true);
}

// kit:begin account — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The pages for the accounts: History, Users and Profile. Each tool keeps its
// own words for them (ROLE_HELP, ACTION_TEXT, RESULT_CLASS, detailCell).
function notice(text) {
  return h('div', { class: 'notice' }, text);
}

function when(unixSeconds) {
  return unixSeconds ? new Date(unixSeconds * 1000).toLocaleString() : '—';
}

// History: who did what, newest first, 50 at a time.
async function historyPage(container) {
  const body = h('tbody');
  const more = button('Load more', 'btn', () => load());
  more.hidden = true;
  const status = h('div');
  let before = 0;

  container.replaceChildren(
    pageHead('History', 'Who did what, and how it ended. Refused attempts are here too.'),
    status,
    h('table', {},
      h('thead', {}, h('tr', {}, th('When'), th('Who'), th('What'), th('Target'), th('Result'), th('Details'))),
      body),
    h('div', { class: 'toolbar' }, more));

  async function load() {
    more.disabled = true;
    const r = await api('GET', '/api/history?limit=50' + (before ? '&before=' + before : ''));
    more.disabled = false;
    if (!r.ok) {
      status.replaceChildren(notice(r.data.error));
      return;
    }
    status.replaceChildren();
    for (const e of r.data.events) {
      body.append(h('tr', {},
        h('td', { class: 'num' }, when(e.at)),
        h('td', { title: e.ip || null }, e.username || h('span', { class: 'sub' }, 'not logged in')),
        h('td', {}, ACTION_TEXT[e.action] || e.action),
        h('td', {}, e.target),
        h('td', {}, h('span', { class: RESULT_CLASS[e.result] || '' }, e.result)),
        h('td', { class: 'wrap sub' }, detailCell(e))));
      before = e.id;
    }
    more.hidden = !r.data.more;
    if (body.children.length === 0) status.replaceChildren(emptyText('Nothing has happened yet.'));
  }
  await load();
}

const ROLES = ['viewer', 'operator', 'admin'];

function roleSelect(current) {
  return h('select', { class: 'input' },
    ROLES.map((role) => h('option', { value: role, selected: role === current }, role + ' — ' + ROLE_HELP[role])));
}

async function usersPage(container) {
  const r = await api('GET', '/api/users');
  if (!r.ok) {
    container.replaceChildren(pageHead('Users'), notice(r.data.error));
    return;
  }
  const users = r.data.users;

  // Nobody changes their own account here: the server refuses it as well, and
  // the menu is simply not offered for the row of the person looking.
  const rows = users.map((u) => {
    const isMe = u.id === me.id;
    const base = '/api/users/' + u.id;
    return h('tr', {},
      h('td', { class: 'name' }, u.username, isMe ? h('span', { class: 'tag' }, 'you') : null),
      h('td', {}, u.role),
      h('td', {}, dot(u.disabled ? 'off' : 'ok'), u.disabled ? 'Disabled' : 'Active'),
      h('td', { class: 'sub' }, u.totp_enabled ? 'Enabled' : 'Not set up'),
      h('td', { class: 'num sub' }, when(u.created_at)),
      h('td', { class: 'col-act' }, isMe ? null : rowMenu([
        { label: 'Change role…', run: () => changeRoleDialog(u) },
        { label: 'Reset password…', run: () => resetPasswordDialog(u) },
        { label: 'Reset OTP…', run: () => resetOTPDialog(u) },
        u.disabled
          ? { label: 'Enable', run: async () => { await api('POST', base + '/enable'); route(); } }
          : { label: 'Disable…', danger: true, run: () => disableDialog(u) },
      ])));
  });

  container.replaceChildren(
    pageHead('Users', 'The people who can log in, and what each may do.',
      button('Create user', 'btn btn-primary', createUserDialog)),
    h('table', {},
      h('thead', {}, h('tr', {}, th('Name'), th('Role'), th('Status'), th('OTP'), th('Created'), th('', 'col-act'))),
      h('tbody', {}, rows)));
}

function createUserDialog() {
  const name = input({ type: 'text', autocomplete: 'off', autocapitalize: 'none', spellcheck: 'false', required: '' });
  const password = input({ type: 'password', autocomplete: 'new-password', required: '' });
  const role = roleSelect('viewer');
  openDialog({
    title: 'Create user',
    submitLabel: 'Create',
    body: [
      field('Username', name, 'Lowercase letters, digits, dot, dash or underscore.'),
      field('Password', password, 'At least 10 characters. Tell them to change it on their Profile page. They set up an authenticator app at their first login.'),
      field('Role', role),
    ],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users', { username: name.value, password: password.value, role: role.value });
      if (!message) route();
      return message;
    },
  });
}

function changeRoleDialog(u) {
  const role = roleSelect(u.role);
  openDialog({
    title: 'Change role of ' + u.username,
    submitLabel: 'Change role',
    body: [field('Role', role)],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users/' + u.id + '/role', { role: role.value });
      if (!message) route();
      return message;
    },
  });
}

function resetPasswordDialog(u) {
  const password = input({ type: 'password', autocomplete: 'new-password', required: '' });
  openDialog({
    title: 'Reset the password of ' + u.username,
    submitLabel: 'Reset password',
    body: [
      h('p', {}, 'They are signed out everywhere at once, and log in with the new password.'),
      field('New password', password, 'At least 10 characters.'),
    ],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users/' + u.id + '/password', { password: password.value });
      if (!message) route();
      return message;
    },
  });
}

function resetOTPDialog(u) {
  openDialog({
    title: 'Reset authenticator for ' + u.username + '?',
    submitLabel: 'Reset OTP',
    danger: true,
    body: [h('p', {}, 'They are signed out everywhere at once and must set up a new authenticator app on their next login.')],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users/' + u.id + '/totp-reset');
      if (!message) route();
      return message;
    },
  });
}

function disableDialog(u) {
  openDialog({
    title: 'Disable ' + u.username + '?',
    submitLabel: 'Disable',
    danger: true,
    body: [h('p', {}, 'They are signed out at once and cannot log in until you enable them again. Their History stays.')],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/users/' + u.id + '/disable');
      if (!message) route();
      return message;
    },
  });
}

async function profilePage(container) {
  const r = await api('GET', '/api/me/sessions');
  const sessions = r.ok ? r.data.sessions : [];

  const others = sessions.filter((s) => !s.current).length;
  const signOutOthers = button('Sign out everywhere else', 'btn', async () => {
    signOutOthers.disabled = true;
    await api('POST', '/api/me/sessions/revoke-others');
    route();
  });
  signOutOthers.disabled = others === 0;

  container.replaceChildren(
    pageHead('Profile'),
    h('dl', { class: 'facts' },
      h('dt', {}, 'Username'), h('dd', {}, me.username),
      h('dt', {}, 'Role'), h('dd', {}, me.role, h('span', { class: 'sub' }, ' — ' + ROLE_HELP[me.role])),
      h('dt', {}, 'Password'), h('dd', {}, button('Change password…', 'btn btn-small', changePasswordDialog)),
      h('dt', {}, 'Two-factor authentication'), h('dd', {},
        me.totp_enabled ? 'Enabled (TOTP)' : 'Not set up',
        me.totp_enabled ? button('Reset authenticator…', 'btn btn-small', resetMyTOTPDialog) : null)),
    sectionHead('Sessions', 'Where you are logged in. A session ends after seven days.', signOutOthers),
    r.ok
      ? h('table', {},
        h('thead', {}, h('tr', {}, th('Signed in'), th('Last used'), th('From'), th('Browser'))),
        h('tbody', {}, sessions.map((s) => h('tr', {},
          h('td', { class: 'num' }, when(s.created_at), s.current ? h('span', { class: 'tag' }, 'this one') : null),
          h('td', { class: 'num' }, when(s.last_used_at)),
          h('td', {}, s.ip),
          h('td', { class: 'wrap sub', title: s.user_agent }, s.user_agent.slice(0, 60))))))
      : notice(r.data.error));
}

function changePasswordDialog() {
  const current = input({ type: 'password', autocomplete: 'current-password', required: '' });
  const next = input({ type: 'password', autocomplete: 'new-password', required: '' });
  const again = input({ type: 'password', autocomplete: 'new-password', required: '' });
  openDialog({
    title: 'Change your password',
    submitLabel: 'Change password',
    body: [
      field('Current password', current),
      field('New password', next, 'At least 10 characters. Your other sessions are signed out.'),
      field('New password again', again),
    ],
    onSubmit: async () => {
      if (next.value !== again.value) return 'The two new passwords are not the same.';
      const message = await submitting('POST', '/api/me/password', { current: current.value, new: next.value });
      if (!message) route();
      return message;
    },
  });
}

function resetMyTOTPDialog() {
  const password = input({ type: 'password', autocomplete: 'current-password', required: '' });
  const code = codeInput();
  openDialog({
    title: 'Reset your authenticator',
    submitLabel: 'Reset authenticator',
    danger: true,
    body: [
      h('p', {}, 'This signs you out everywhere and clears your current authenticator key. You will set up a new authenticator on your next login.'),
      field('Current password', password),
      field('Current one-time code', code, 'Enter the 6-digit code from your current authenticator app.'),
    ],
    onSubmit: async () => {
      const message = await submitting('POST', '/api/me/totp/reset', { password: password.value, code: code.value });
      if (!message) showLogin('Your authenticator was reset. Log in to set up a new one.');
      return message;
    },
  });
}
// kit:end account

// -------------------------------------------------------------- Settings

// Nothing to fetch: the addresses came with /api/me. The page is static, so the
// poll never redraws the form under the admin's hands.
async function loadSettings() {
  return null;
}

function renderSettings() {
  if (!isAdmin()) return [h('div', { class: 'notice' }, 'Only admins can change the settings.')];
  const links = (me && me.links) || {};
  const inputs = OTHER_DASHBOARDS.map(([key]) => h('input', {
    class: 'input', type: 'url', placeholder: 'https://…', autocomplete: 'off', value: links[key] || '',
  }));
  const message = h('div', { role: 'status' });
  const save = h('button', { class: 'btn btn-primary', type: 'submit' }, 'Save');
  const form = h('form', { class: 'settings-form' },
    OTHER_DASHBOARDS.map(([, label], i) => field(label + ' address', inputs[i])),
    h('p', { class: 'sub' }, 'Only https:// addresses. An empty field hides that link for everybody.'),
    message,
    h('div', { class: 'page-actions' }, save));
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    const body = {};
    OTHER_DASHBOARDS.forEach(([key], i) => { body[key] = inputs[i].value; });
    save.disabled = true;
    const result = await api('POST', '/api/settings/links', body);
    save.disabled = false;
    if (!result.ok) {
      message.className = 'form-error';
      message.textContent = result.data.error;
      return;
    }
    me.links = {};
    for (const [key, value] of Object.entries(result.data)) {
      if (value) me.links[key] = value;
    }
    OTHER_DASHBOARDS.forEach(([key], i) => { inputs[i].value = me.links[key] || ''; });
    renderNav();
    message.className = 'sub';
    message.textContent = 'Saved.';
  });
  return [
    pageHead('Settings', 'Where the other dashboards of this installation are and browser preferences.'),
    h('h2', {}, 'Other dashboards'),
    form,
    sectionHead('Interface', 'Preferences stored locally in this browser.'),
    h('div', { class: 'settings-form' },
      commandsSwitch(),
      h('p', { class: 'note' }, 'Shows the underlying kubectl and system commands on pages and in confirm/result dialogs ("By hand", "Will run", "Ran").')),
  ];
}

// --------------------------------------------------------------- sidebar

function isAdmin() { return !!(me && me.role === 'admin'); }
function canOperate() { return !!(me && (me.role === 'operator' || me.role === 'admin')); }

const NAV_GROUPS_KEY = 'orchestra-node-nav-groups';

function loadNavGroupState() {
  try {
    const raw = localStorage.getItem(NAV_GROUPS_KEY);
    if (raw) {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === 'object') return parsed;
    }
  } catch (err) { /* default open */ }
  return { workloads: true, resources: true };
}

function saveNavGroupState(state) {
  try { localStorage.setItem(NAV_GROUPS_KEY, JSON.stringify(state)); } catch (err) { /* ignore */ }
}

function navStructure() {
  return {
    top: [
      { href: '#/', label: 'Overview', icon: ICON_OVERVIEW },
      { href: '#/nodes', label: 'Nodes', icon: ICON_NODES },
    ],
    groups: [
      {
        id: 'workloads',
        label: 'Workloads',
        items: [
          { href: '#/workloads', label: 'Workloads', icon: ICON_WORKLOADS },
          { href: '#/pods', label: 'Pods', icon: ICON_PODS },
          canOperate() ? { href: '#/deploy', label: 'Deploy', icon: ICON_DEPLOY } : null,
        ].filter(Boolean),
      },
      {
        id: 'resources',
        label: 'Resources',
        items: [
          { href: '#/topology', label: 'Topology', icon: ICON_TOPOLOGY },
          { href: '#/helm', label: 'Helm', icon: ICON_HELM },
          { href: '#/network', label: 'Network', icon: ICON_NETWORK },
          { href: '#/config', label: 'Config', icon: ICON_CONFIG },
          { href: '#/storage', label: 'Storage', icon: ICON_STORAGE },
          { href: '#/namespaces', label: 'Namespaces', icon: ICON_NAMESPACES },
        ],
      },
    ],
    admin: [
      { href: '#/cluster', label: 'Cluster', icon: ICON_CLUSTER },
      { href: '#/history', label: 'History', icon: ICON_HISTORY },
      isAdmin() ? { href: '#/users', label: 'Users', icon: ICON_USERS } : null,
      isAdmin() ? { href: '#/settings', label: 'Settings', icon: ICON_SETTINGS } : null,
    ].filter(Boolean),
  };
}

// The other dashboards this tool links to, in sidebar order: settings key, label, and badge.
const OTHER_DASHBOARDS = [
  ['headnode_url', 'Headnode', '/headnode-mark.svg'],
  ['infra_url', 'Infra-node', '/infra-node-sole.svg'],
  ['factory_url', 'Factory-node', '/factory-node-sole.svg'],
];

// kit:begin links — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// An address goes into an href only when it is https: the server checks the
// same when it is saved, and this keeps a bad value from ever becoming a link.
function safeDashboardURL(url) {
  return typeof url === 'string' && /^https:\/\/[^\s]+$/.test(url) ? url : '';
}

// The links under the nav: other apps, so each opens in a new tab. Nothing
// when none is set. OTHER_DASHBOARDS is the tool's own list ([key, label, logo]).
// The badge is each dashboard's own Special Node (OD-35, headnode's D-94), not a generic icon.
function otherDashboardLinks() {
  const links = (me && me.links) || {};
  const items = OTHER_DASHBOARDS
    .filter(([key]) => safeDashboardURL(links[key]))
    .map(([key, label, logo]) => h('a', { href: links[key], target: '_blank', rel: 'noopener noreferrer' },
      logo ? h('img', { class: 'nav-logo', src: logo, alt: '' }) : icon(ICON_EXTERNAL),
      label + ' ↗'));
  return items.length > 0 ? [h('div', { class: 'nav-label' }, 'Other dashboards'), ...items] : [];
}
// kit:end links

function renderNav() {
  const active = currentRoute().nav;
  const s = navStructure();
  const groupState = loadNavGroupState();
  const navLink = (item) => h('a', { href: item.href, class: item.href === active ? 'active' : null }, icon(item.icon), item.label);

  const groupNodes = s.groups.map((g) => {
    const hasActive = g.items.some((item) => item.href === active);
    const isOpen = hasActive || groupState[g.id] !== false;
    const toggle = h('button', {
      type: 'button',
      class: 'nav-group-toggle',
      'aria-expanded': isOpen ? 'true' : 'false',
    }, g.label, icon(ICON_CHEVRON));
    const wrap = h('div', { class: 'nav-group' + (isOpen ? ' open' : '') },
      toggle,
      h('div', { class: 'nav-group-items' }, g.items.map(navLink)));
    toggle.addEventListener('click', () => {
      const next = !wrap.classList.contains('open');
      wrap.classList.toggle('open', next);
      toggle.setAttribute('aria-expanded', next ? 'true' : 'false');
      const cur = loadNavGroupState();
      cur[g.id] = next;
      saveNavGroupState(cur);
    });
    return wrap;
  });

  document.getElementById('nav').replaceChildren(
    ...s.top.map(navLink),
    ...groupNodes,
    ...otherDashboardLinks(),
    ...(s.admin.length > 0 ? [h('div', { class: 'nav-label' }, 'Admin'), ...s.admin.map(navLink)] : []));
}

// "v1.28.10+k3s1 · running" under the name at the top of the sidebar.
async function loadServerLine() {
  if (!me || document.hidden) return;
  const line = document.getElementById('server-line');
  try {
    const s = await fetchJSON('/api/status');
    if (s.remote) {
      line.textContent = 'remote · ' + (s.active_context || 'context');
      return;
    }
    const tag = k3sVersionTag(s.version);
    if (!s.installed) line.textContent = 'k3s not installed';
    else line.textContent = (tag || 'k3s') + ' · ' + (s.running ? 'running' : 'stopped');
  } catch (err) {
    line.textContent = '';
  }
}

// ------------------------------------------------------------------- login

const view = document.getElementById('view');
let me = null; // logged-in user from /api/me

// kit:begin login — from otherDashboard/kit (OD-36): edit it there, then run kitcheck -sync
// The tool's name and logo, read from the sidebar, so the login screens show
// each tool's own (OD-35) and this code names none.
function toolName() {
  return document.querySelector('.sidebar .org-text').firstElementChild.textContent.trim();
}

function loginHeading() {
  const logo = document.querySelector('.sidebar .org-logo');
  return h('div', { class: 'org' }, h('img', { class: 'org-logo', src: logo.getAttribute('src'), alt: '' }), toolName());
}

function codeInput() {
  return input({ type: 'text', name: 'code', inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: '12', placeholder: '123456', required: '' });
}

// The second step of a login: the password again with the one-time code. The
// password is held only in this closure, never stored.
function submitCode(form, username, password, code, error, submit) {
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    submit.disabled = true;
    error.textContent = '';
    const r = await api('POST', '/api/login', { username, password, code: code.value.trim() });
    if (!r.ok) {
      error.textContent = r.data.error;
      code.value = '';
      code.focus();
      submit.disabled = false;
      return;
    }
    me = r.data;
    showApp();
  });
}

// The login page: the sidebar is hidden (body.logged-out) and the card sits on
// the app background. Every account has two-factor authentication (OD-22), so
// a right password leads to the code step, or to setting it up the first time.
function showLogin(message) {
  me = null;
  closeMenu();
  leaveApp();
  document.title = 'Log in · ' + toolName();
  document.body.classList.add('logged-out');
  document.querySelectorAll('dialog').forEach((d) => d.close());
  document.getElementById('nav').replaceChildren();
  document.getElementById('sidebar-foot').replaceChildren();
  document.getElementById('server-line').textContent = '';

  const name = input({ type: 'text', name: 'username', autocomplete: 'username', autocapitalize: 'none', spellcheck: 'false', required: '' });
  const password = input({ type: 'password', name: 'password', autocomplete: 'current-password', required: '' });
  const error = h('div', { class: 'form-error', role: 'alert' }, message || '');
  const submit = h('button', { class: 'btn btn-primary', type: 'submit' }, 'Log in');
  const form = h('form', { class: 'login' },
    loginHeading(),
    field('Username', name),
    field('Password', password),
    error, submit);

  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    submit.disabled = true;
    error.textContent = '';
    const username = name.value;
    const pass = password.value;
    const r = await api('POST', '/api/login', { username, password: pass });
    if (!r.ok) {
      error.textContent = r.data.error;
      password.value = '';
      submit.disabled = false;
      return;
    }
    if (r.data.totp_setup) {
      showTOTPSetup(username, pass, r.data.secret, r.data.otpauth_uri);
      return;
    }
    if (r.data.totp_required) {
      showTOTPCode(username, pass);
      return;
    }
    me = r.data;
    showApp();
  });

  view.replaceChildren(form);
  name.focus();
}

function showTOTPSetup(username, password, secret, otpauthURI) {
  const code = codeInput();
  const error = h('div', { class: 'form-error', role: 'alert' });
  const submit = h('button', { class: 'btn btn-primary', type: 'submit' }, 'Verify and log in');
  const back = button('Back', 'btn', () => showLogin());
  const form = h('form', { class: 'login login-wide' },
    loginHeading(),
    h('p', { class: 'sub' }, 'Two-factor authentication is required for every account. Add this key to your authenticator app (Google Authenticator, 1Password, Authy, etc.), then enter the 6-digit code.'),
    h('div', { class: 'login-label' }, 'Secret key (Base32)'),
    codeBlock(secret),
    h('div', { class: 'login-label' }, 'Authenticator URI'),
    codeBlock(otpauthURI),
    field('One-time code', code),
    h('div', { class: 'login-back' }, back),
    error, submit);
  submitCode(form, username, password, code, error, submit);

  view.replaceChildren(form);
  code.focus();
}

function showTOTPCode(username, password) {
  const code = codeInput();
  const error = h('div', { class: 'form-error', role: 'alert' });
  const submit = h('button', { class: 'btn btn-primary', type: 'submit' }, 'Verify');
  const back = button('Back', 'btn', () => showLogin());
  const form = h('form', { class: 'login' },
    loginHeading(),
    h('p', { class: 'sub' }, 'Enter the 6-digit code from your authenticator app for ' + username + '.'),
    field('One-time code', code),
    h('div', { class: 'login-back' }, back),
    error, submit);
  submitCode(form, username, password, code, error, submit);

  view.replaceChildren(form);
  code.focus();
}
// kit:end login

function showApp() {
  document.body.classList.remove('logged-out');
  view.replaceChildren(h('div', { class: 'empty' }, 'Loading…'));
  renderNav();
  renderSidebarFoot();
  loadServerLine();
  routeId++;
  lastKey = null;
  refresh();
}

// ------------------------------------------------------------------- loop

const POLL_MS = 15000; // calmer 15 s cadence (OD-21), matching infra-manager

let routeId = 0;       // changes on navigation, so a slow reply for the old page is dropped
let lastKey = null;    // what is on screen now, so an unchanged reply does not redraw
let inFlight = -1;     // the routeId that is being fetched, so polls do not pile up

// Called by the kit's showLogin: the page loop drops whatever it was fetching,
// so nothing of the last person's page is drawn on the login screen.
function leaveApp() {
  routeId++;
  lastKey = null;
  inFlight = -1;
}

// static: drawn once per visit, never by the poll (the Deploy form would be wiped).
// page: one of the kit's pages, an async function that draws itself into the box it
// is given; also drawn once per visit, so "Load more" and open menus survive the poll.
const routes = [
  { pattern: /^#\/nodes$/, load: loadNodes, render: renderNodes, nav: '#/nodes', title: 'Nodes' },
  { pattern: /^#\/workloads$/, load: loadWorkloads, render: renderWorkloads, nav: '#/workloads', title: 'Workloads' },
  { pattern: /^#\/pods$/, load: loadPods, render: renderPods, nav: '#/pods', title: 'Pods' },
  { pattern: /^#\/topology$/, load: () => loadTopology(), render: (d) => renderTopology(d), nav: '#/topology', title: 'Topology' },
  { pattern: /^#\/helm$/, load: () => loadHelm(), render: (d) => renderHelm(d), nav: '#/helm', title: 'Helm' },
  { pattern: /^#\/network$/, load: loadNetwork, render: renderNetwork, nav: '#/network', title: 'Network' },
  { pattern: /^#\/namespaces$/, load: loadNamespaces, render: renderNamespaces, nav: '#/namespaces', title: 'Namespaces' },
  { pattern: /^#\/deploy$/, load: () => loadDeploy(), render: (d) => renderDeploy(d), nav: '#/deploy', title: 'Deploy', static: true },
  { pattern: /^#\/config$/, load: loadConfig, render: renderConfig, nav: '#/config', title: 'Config' },
  { pattern: /^#\/storage$/, load: loadStorage, render: renderStorage, nav: '#/storage', title: 'Storage' },
  { pattern: /^#\/cluster$/, load: () => loadCluster(), render: (s) => renderCluster(s), nav: '#/cluster', title: 'Cluster' },
  { pattern: /^#\/history$/, page: historyPage, nav: '#/history', title: 'History' },
  { pattern: /^#\/users$/, page: usersPage, nav: '#/users', title: 'Users' },
  { pattern: /^#\/settings$/, load: loadSettings, render: renderSettings, nav: '#/settings', title: 'Settings', static: true },
  { pattern: /^#\/profile$/, page: profilePage, nav: '#/profile', title: 'Profile' },
];

function currentRoute() {
  for (const rt of routes) {
    if (rt.pattern.test(location.hash)) return rt;
  }
  return { load: loadOverview, render: renderOverview, nav: '#/', title: 'Overview' };
}

// Redraw now, after something changed. A static page keeps its own state.
function refreshNow() {
  if (!me || currentRoute().static || currentRoute().page) return;
  lastKey = null;
  refresh(true);
}

async function refresh(force) {
  if (!me) return;
  if (document.hidden) return; // nobody is looking, do not run kubectl
  if (openMenu) return;        // do not redraw under an open menu
  if (!force && document.activeElement && view.contains(document.activeElement) && document.activeElement.tagName === 'INPUT') return;
  const rt = currentRoute();
  const myRoute = routeId;
  if (inFlight === myRoute) return;

  if (rt.page) {
    if (lastKey === 'page:' + location.hash) return;
    inFlight = myRoute;
    // Drawn into a detached box so a slow answer for a page already left is dropped.
    const box = h('div');
    try {
      await rt.page(box);
    } catch (err) {
      box.replaceChildren(h('div', { class: 'notice' }, 'This page could not be drawn: ' + err.message));
    }
    if (inFlight === myRoute) inFlight = -1;
    if (!me || myRoute !== routeId) return;
    lastKey = 'page:' + location.hash;
    document.title = rt.title + ' · orchestra-node';
    view.replaceChildren(...box.childNodes);
    return;
  }
  if (rt.static && lastKey === 'static:' + location.hash) return;

  inFlight = myRoute;
  let key;
  let build;
  try {
    const data = await rt.load();
    // The minute is part of the key because "5m" becomes "6m" without the data changing.
    key = rt.static ? 'static:' + location.hash : JSON.stringify(data) + '@' + Math.floor(Date.now() / 60000);
    build = () => {
      document.title = rt.title + ' · orchestra-node';
      return rt.render(data);
    };
  } catch (err) {
    if (!me) return; // 401 already switched to the login form
    key = 'error:' + err.message;
    build = () => [h('div', { class: 'notice' }, 'Cannot reach the server (' + err.message + '). Retrying…')];
  }
  if (inFlight === myRoute) inFlight = -1;

  if (!me || myRoute !== routeId) return;
  if (key === lastKey) return;
  lastKey = key;
  // Redrawing only when something changed also keeps text you selected from
  // disappearing every few seconds.
  try {
    view.replaceChildren(...build());
  } catch (err) {
    // A bug in a page must not leave the screen blank with no word of why.
    lastKey = null;
    view.replaceChildren(h('div', { class: 'notice' }, 'This page could not be drawn: ' + err.message));
  }
}

window.addEventListener('hashchange', () => {
  if (!me) return;
  routeId++;
  lastKey = null;
  closeMenu();
  renderNav(); // moves the highlight to the new page
  refresh();
});
document.addEventListener('visibilitychange', () => {
  if (me && !document.hidden) {
    loadServerLine();
    refresh();
  }
});

// The user block at the bottom of the sidebar.
function renderSidebarFoot() {
  document.getElementById('sidebar-foot').replaceChildren(userBlock());
}

setInterval(loadServerLine, 30000);
setInterval(refresh, POLL_MS);

(async function start() {
  setCommandsOn(commandsOn());
  const r = await api('GET', '/api/me');
  if (r.ok) {
    me = r.data;
    showApp();
  } else {
    showLogin();
  }
})();
