'use strict';

// Cluster page: k3s service lifecycle, join token, kubeconfig download,
// config.yaml viewer, and Traefik/fast-node-monitor toggles.
// Loaded after app.js via <script defer>.

async function loadCluster() {
  return fetchJSON('/api/status');
}

function renderCluster(s) {
  const admin = isAdmin();
  const actions = [];
  if (admin && !s.installed) {
    actions.push(iconButton('Install k3s', ICON_DOWNLOAD, 'btn btn-primary', () => installDialog(s)));
  } else if (admin && s.running) {
    actions.push(iconButton('Add worker node', ICON_PLUS, 'btn btn-primary', () => addWorkerDialog(s)));
  }
  const head = pageHead('Cluster', 'The k3s server on this machine: its service, its join token and its settings.', actions);
  const hand = byHand([], ['systemctl status k3s', 'journalctl -u k3s -n 50 --no-pager', 'k3s --version',
    'kubectl get nodes -o wide', 'kubectl get pods -A']);

  if (!s.installed) {
    return [head, hand, h('div', { class: 'empty' }, 'k3s is not installed on this machine yet.', h('div', { class: 'sub' }, admin ? 'Install it to make this machine the control plane of a new cluster.' : 'Ask an administrator to install k3s.'))];
  }

  const small = (label, className, onClick) => button(label, 'btn btn-small ' + className, onClick);
  const row = (label, ...content) => [h('dt', {}, label), h('dd', {}, content)];

  const service = s.running
    ? row('Service', dot('ok'), 'Running',
      admin ? small('Restart', '', () => serviceDialog('restart')) : null,
      admin ? small('Stop', 'btn-danger-text', () => serviceDialog('stop')) : null)
    : row('Service', dot('off'), 'Stopped', admin ? small('Start', '', () => serviceDialog('start')) : null);

  const joinHost = s.public_domain || s.control_plane_ip;
  return [
    head,
    hand,
    h('h2', {}, 'This machine'),
    h('dl', { class: 'facts' },
      service,
      row('Version', h('span', { class: 'mono' }, s.version || '—'), admin ? small('Upgrade…', '', () => upgradeDialog(s)) : null),
      row('Join address', h('span', { class: 'mono' }, joinHost ? 'https://' + hostPort(joinHost, 6443) : '—')),
      admin ? row('Join token', small('Show…', '', tokenDialog)) : null,
      admin ? row('kubeconfig', small('Download…', '', () => kubeconfigDialog(s))) : null,
      row('config.yaml', small('View', '', configDialog))),
    h('h2', {}, 'Settings'),
    h('dl', { class: 'facts' },
      row('Traefik ingress', dot(s.traefik_enabled ? 'ok' : 'off'), s.traefik_enabled ? 'On (uses ports 80 and 443)' : 'Off',
        admin ? small(s.traefik_enabled ? 'Turn off…' : 'Turn on…', '', () => traefikDialog(s)) : null),
      row('Fast node detection', dot(s.fast_node_monitor ? 'ok' : 'off'), s.fast_node_monitor ? 'On (about 16 s)' : 'Off (about 40 s)',
        admin ? small(s.fast_node_monitor ? 'Turn off…' : 'Turn on…', '', () => fastNodeDialog(s)) : null)),
    h('p', { class: 'note' }, 'Both settings are written to config.yaml and restart k3s. Pods that are running keep running while it restarts.'),
    admin ? h('h2', {}, 'Remove') : null,
    admin ? h('dl', { class: 'facts' },
      row('Uninstall k3s', h('span', { class: 'sub' }, 'Removes k3s and all of its data from this machine.'),
        small('Uninstall…', 'btn-danger-text', uninstallDialog))) : null,
  ].filter(Boolean);
}

function browserDomain() {
  const host = location.hostname || '';
  if (!host || host === 'localhost' || /^\d+\.\d+\.\d+\.\d+$/.test(host) || host.includes(':')) return '';
  return host;
}

function installDialog(s) {
  const detectedDomain = browserDomain();
  const publicServer = h('input', { type: 'checkbox' });
  publicServer.checked = (location.protocol === 'https:' && !!detectedDomain) || !!s.caddy_running;
  const ip = h('input', { class: 'input', value: s.control_plane_ip || '', autocomplete: 'off' });
  const externalIP = h('input', { class: 'input mono', placeholder: '203.0.113.10', autocomplete: 'off' });
  const domain = h('input', { class: 'input mono', value: detectedDomain, placeholder: 'k3s.example.com', autocomplete: 'off' });
  const version = h('input', { class: 'input mono', value: s.default_version || '', autocomplete: 'off' });
  const lxc = h('input', { type: 'checkbox' });
  const traefik = h('input', { type: 'checkbox' });

  const extBox = field('Public IP address (optional)', externalIP, 'For cloud NAT VPSs whose network interface only has a private IP (like 10.x): written to node-external-ip and tls-san. Leave empty if the address above is already public.');
  const domainBox = field('Public domain name', domain, 'Added to tls-san so kubectl on your laptop trusts the certificate.');
  const portsNote = h('p', { class: 'sub' },
    'Firewall ports on a VPS: open 22/tcp (SSH), 80 & 443/tcp (Caddy), 6443/tcp (Kubernetes API, workers/you) and 51820/udp (WireGuard, workers). Keep 8085/tcp and 10250/tcp closed from outside.');
  const caddyNote = s.caddy_running
    ? h('p', { class: 'sub' }, 'Caddy is running on this machine, so Traefik defaults to off to avoid hijacking ports 80 and 443.')
    : null;

  const syncMode = () => {
    const pub = publicServer.checked;
    extBox.hidden = !pub;
    domainBox.hidden = !pub;
    portsNote.hidden = !pub;
    if (pub) {
      lxc.checked = false;
      lxc.disabled = true;
      traefik.checked = true;
      traefik.disabled = true;
    } else {
      lxc.disabled = false;
      lxc.checked = !s.caddy_running;
      traefik.disabled = false;
      traefik.checked = !!s.caddy_running;
    }
  };
  publicServer.addEventListener('change', syncMode);
  syncMode();

  openDialog({
    title: 'Install k3s',
    body: [
      h('p', { class: 'sub' }, 'Makes this machine the control plane of a new cluster. It downloads the official installer, so it needs internet access.'),
      caddyNote,
      check(publicServer, 'Install for a public server (VPS behind Caddy)'),
      field('Control plane address (node-ip)', ip, s.available_ips && s.available_ips.length > 1 ? 'This machine also has: ' + s.available_ips.join(', ') : 'The local interface IP on this machine (written to node-ip).'),
      extBox,
      domainBox,
      portsNote,
      field('k3s version', version, 'Empty installs the newest stable version. v1.28 is known to run in a Proxmox container.'),
      check(lxc, 'This machine is a Proxmox container'),
      check(traefik, 'Do not install Traefik (keeps ports 80 and 443 free for Caddy)'),
      livePreview('install', () => ({ version: version.value.trim() }), [version]),
    ].filter(Boolean),
    submitLabel: 'Install',
    onSubmit: async () => {
      runTask('Install k3s', '/api/cluster/install', {
        control_plane_ip: ip.value.trim(),
        external_ip: publicServer.checked ? externalIP.value.trim() : '',
        public_server: publicServer.checked,
        domain: publicServer.checked ? domain.value.trim() : '',
        version: version.value.trim(),
        lxc: lxc.checked,
        disable_traefik: traefik.checked,
      });
      return null;
    },
  });
}

function upgradeDialog(s) {
  const version = h('input', { class: 'input mono', value: s.default_version || '', required: '', autocomplete: 'off' });
  openDialog({
    title: 'Upgrade k3s',
    body: [
      h('p', {}, 'Now: ' + (s.version || 'unknown')),
      field('Upgrade to', version, 'For example v1.29.6+k3s1. Skip at most one minor version at a time.'),
      livePreview('upgrade', () => ({ version: version.value.trim() || '<version>' }), [version]),
      h('p', { class: 'sub' }, 'The k3s service restarts. Pods keep running, but the API does not answer for a minute. Upgrade the workers after this: run their join command again with the same version.'),
    ],
    submitLabel: 'Upgrade',
    onSubmit: async () => {
      runTask('Upgrade k3s', '/api/cluster/upgrade', { version: version.value.trim() });
      return null;
    },
  });
}

function serviceDialog(action) {
  const run = () => api('POST', '/api/cluster/service', { action });
  if (action === 'start') {
    run().then((result) => {
      resultDialog(result.ok ? 'k3s started' : 'Could not start k3s', result);
      loadServerLine();
      refreshNow();
    });
    return;
  }
  confirmDialog({
    title: (action === 'stop' ? 'Stop' : 'Restart') + ' k3s?',
    message: action === 'stop'
      ? 'The API stops answering and no pod is managed until k3s is started again. Pods on this machine stop; the workers keep theirs running.'
      : 'The API does not answer for about a minute. Pods keep running.',
    confirmLabel: action === 'stop' ? 'Stop k3s' : 'Restart k3s',
    danger: action === 'stop',
    preview: previewBlock('service', { action }),
    onConfirm: async () => {
      const result = await run();
      loadServerLine();
      return result;
    },
  });
}

function tokenDialog() {
  const password = h('input', { class: 'input', type: 'password', autocomplete: 'current-password', required: '' });
  openDialog({
    title: 'Join token',
    body: [
      h('p', {}, 'A machine that has this token can join the cluster. Enter your password to see it.'),
      field('Password', password),
    ],
    submitLabel: 'Show',
    onSubmit: async () => {
      const result = await api('POST', '/api/cluster/token', { password: password.value });
      password.value = '';
      if (!result.ok) return result.data.error;
      return [
        h('p', {}, 'A machine that has this token can join the cluster. Treat it like a password.'),
        codeBlock(result.data.token),
        commandsBlock('By hand', ['cat /var/lib/rancher/k3s/server/node-token']),
      ];
    },
  });
}

function kubeconfigDialog(s) {
  const defaultServer = s.public_domain || browserDomain() || s.control_plane_ip || '';
  const server = h('input', { class: 'input', value: defaultServer, autocomplete: 'off' });
  const password = h('input', { class: 'input', type: 'password', autocomplete: 'current-password', required: '' });
  openDialog({
    title: 'Download kubeconfig',
    body: [
      h('p', {}, 'The file that lets kubectl on another computer manage this cluster. It gives full control: keep it private.'),
      field('Server address', server, 'k3s writes 127.0.0.1, which only works on this machine. This domain or IP replaces it.'),
      field('Password', password, 'Enter your password again to download cluster-admin credentials.'),
      h('p', { class: 'sub' }, 'Then run: kubectl --kubeconfig k3s-kubeconfig.yaml get nodes'),
      commandsBlock('By hand', ['scp root@' + (defaultServer || '<server>') + ':/etc/rancher/k3s/k3s.yaml k3s-kubeconfig.yaml',
        '# then change https://127.0.0.1:6443 to https://' + (defaultServer || '<server>') + ':6443 in it']),
    ],
    submitLabel: 'Download',
    onSubmit: async () => {
      let resp;
      try {
        resp = await fetch('/api/cluster/kubeconfig', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ server: server.value.trim(), password: password.value }),
        });
      } catch (err) {
        return 'Cannot reach the server.';
      }
      password.value = '';
      if (resp.status === 401) {
        sessionEnded();
        return null;
      }
      if (!resp.ok) {
        let data = null;
        try { data = await resp.json(); } catch (err) { /* not JSON */ }
        return (data && data.error) || 'Request failed (HTTP ' + resp.status + ').';
      }
      downloadBlob(await resp.blob(), 'k3s-kubeconfig.yaml');
      return null;
    },
  });
}

async function configDialog() {
  const result = await api('GET', '/api/cluster/config');
  textDialog('/etc/rancher/k3s/config.yaml', result.ok ? result.data.output : result.data.error, result.data.commands);
}

function traefikDialog(s) {
  const enable = !s.traefik_enabled;
  openDialog({
    title: enable ? 'Turn Traefik on?' : 'Turn Traefik off?',
    danger: enable && !!s.caddy_running,
    body: [
      h('p', {}, enable
        ? 'Traefik is deployed again and uses ports 80 and 443 on every node. k3s restarts.'
        : 'Traefik is removed, which frees ports 80 and 443 on every node for your own pods. Ingresses stop working. k3s restarts.'),
      enable && s.caddy_running
        ? h('p', { class: 'sub' }, 'Warning: Caddy is running on this machine. Turning Traefik on will hijack ports 80 and 443 via ServiceLB iptables rules and break HTTPS for Caddy sites.')
        : null,
      previewBlock('traefik', { enable }),
    ].filter(Boolean),
    submitLabel: enable ? 'Turn on' : 'Turn off',
    onSubmit: async () => {
      runTask('Traefik', '/api/cluster/traefik', { enable });
      return null;
    },
  });
}

function fastNodeDialog(s) {
  const enable = !s.fast_node_monitor;
  openDialog({
    title: enable ? 'Turn fast node detection on?' : 'Turn fast node detection off?',
    body: [h('p', {}, enable
      ? 'The cluster marks a dead node Not ready after about 16 seconds instead of 40. The frequent checks cost a little more CPU on the control plane. k3s restarts.'
      : 'Back to Kubernetes\' own timing: a dead node is noticed after about 40 seconds. k3s restarts.'),
      previewBlock('fast-node', { enable })],
    submitLabel: enable ? 'Turn on' : 'Turn off',
    onSubmit: async () => {
      runTask('Node detection', '/api/cluster/fast-node-monitor', { enable });
      return null;
    },
  });
}

function uninstallDialog() {
  const password = h('input', { class: 'input', type: 'password', autocomplete: 'current-password', required: '' });
  openDialog({
    title: 'Uninstall k3s?',
    danger: true,
    body: [
      h('p', {}, 'k3s is stopped and removed from this machine, together with /etc/rancher/k3s and /var/lib/rancher/k3s: every workload and the whole cluster state on this control plane are lost.'),
      h('p', { class: 'sub' }, 'The workers are not touched. Run /usr/local/bin/k3s-agent-uninstall.sh on each of them to remove k3s there too.'),
      field('Password', password, 'Enter your password again to confirm uninstalling the cluster.'),
      previewBlock('uninstall', {}),
    ],
    submitLabel: 'Uninstall k3s',
    onSubmit: async () => {
      const pw = password.value;
      password.value = '';
      runTask('Uninstall k3s', '/api/cluster/uninstall', { password: pw });
      return null;
    },
  });
}
