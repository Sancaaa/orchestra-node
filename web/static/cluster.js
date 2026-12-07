'use strict';

// Cluster page: remote kubeconfig context switcher, k3s service lifecycle,
// embedded etcd snapshots, join token, kubeconfig download, config.yaml viewer,
// and Traefik/fast-node-monitor toggles.
// Loaded after app.js via <script defer>.

async function loadCluster() {
  const [status, contexts, snapshots] = await Promise.all([
    fetchJSON('/api/status'),
    fetchJSON('/api/cluster/contexts'),
    fetchJSON('/api/cluster/snapshots'),
  ]);
  return { status, contexts, snapshots };
}

function formatBytes(bytes) {
  if (!bytes || bytes <= 0) return '—';
  const units = ['B', 'KB', 'MB', 'GB'];
  let n = bytes;
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return (i === 0 ? String(n) : n.toFixed(1)) + ' ' + units[i];
}

function renderCluster(d) {
  const s = d.status || {};
  const ctxData = d.contexts || { items: [] };
  const snapData = d.snapshots || { supported: false, snapshots: [] };
  const admin = isAdmin();
  const small = (label, className, onClick) => button(label, 'btn btn-small ' + className, onClick);
  const row = (label, ...content) => [h('dt', {}, label), h('dd', {}, content)];

  const actions = [];
  if (admin && !s.remote) {
    if (!s.installed) {
      actions.push(iconButton('Install k3s', ICON_DOWNLOAD, 'btn btn-primary', () => installDialog(s)));
    } else if (s.running) {
      actions.push(iconButton('Add worker node', ICON_PLUS, 'btn btn-primary', () => addWorkerDialog(s)));
    }
  }
  const head = pageHead('Cluster', 'Switch target cluster context, manage the local k3s control plane, and inspect etcd snapshots.', actions);
  const hand = byHand(
    [snapData],
    ['systemctl status k3s', 'k3s --version', 'k3s etcd-snapshot ls', 'kubectl config get-contexts']);

  const contextsSection = renderContextsSection(s, ctxData, admin, small, row);

  if (s.remote) {
    return [
      head,
      hand,
      h('div', { class: 'notice' },
        'Targeting remote cluster context "', s.active_context || 'remote', '" (', s.active_server || 'unknown server', '). Local control plane, worker join, and etcd snapshot controls are disabled until you switch back to Local cluster. ',
        admin ? small('Switch to local', '', () => selectClusterContext('')) : null),
      contextsSection,
      h('h2', {}, 'This machine (local control plane)'),
      h('p', { class: 'sub' }, 'Paused while targeting a remote context.'),
    ];
  }

  if (!s.installed) {
    return [
      head,
      hand,
      contextsSection,
      h('h2', {}, 'This machine'),
      h('div', { class: 'empty' }, 'k3s is not installed on this machine yet.',
        h('div', { class: 'sub' }, admin
          ? 'Install k3s locally or add a remote kubeconfig context above.'
          : 'Ask an administrator to install k3s or select a remote context.')),
    ];
  }

  const service = s.running
    ? row('Service', dot('ok'), 'Running',
      admin ? small('Restart', '', () => serviceDialog('restart')) : null,
      admin ? small('Stop', 'btn-danger-text', () => serviceDialog('stop')) : null)
    : row('Service', dot('off'), 'Stopped', admin ? small('Start', '', () => serviceDialog('start')) : null);

  const joinHost = s.public_domain || s.control_plane_ip;
  return [
    head,
    hand,
    contextsSection,
    h('h2', {}, 'This machine'),
    h('dl', { class: 'facts' },
      service,
      row('Version', h('span', { class: 'mono' }, s.version || '—'), admin ? small('Upgrade…', '', () => upgradeDialog(s)) : null),
      row('Join address', h('span', { class: 'mono' }, joinHost ? 'https://' + hostPort(joinHost, 6443) : '—')),
      admin ? row('Join token', small('Show…', '', tokenDialog)) : null,
      admin ? row('kubeconfig', small('Download…', '', () => kubeconfigDialog(s))) : null,
      row('config.yaml', small('View', '', configDialog))),
    renderSnapshotsSection(snapData, admin, small),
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

function renderContextsSection(s, ctxData, admin, small, row) {
  const items = ctxData.items || [];
  const activeLabel = s.remote
    ? h('span', {}, dot('ok'), 'Remote · ', h('strong', {}, s.active_context || 'context'), ' ', h('span', { class: 'sub mono' }, s.active_server || ''))
    : h('span', {}, dot(s.installed ? 'ok' : 'warn'), 'Local k3s control plane');

  const rows = [
    h('tr', {},
      h('td', {}, h('div', { class: 'name' }, 'Local cluster'), h('div', { class: 'sub' }, '/etc/rancher/k3s/k3s.yaml')),
      h('td', { class: 'mono col-hide' }, 'localhost'),
      h('td', {}, !s.remote ? tag('Active', 'tag-ok') : h('span', { class: 'sub' }, 'Standby')),
      admin ? h('td', { class: 'col-act' }, s.remote ? small('Use', '', () => selectClusterContext('')) : null) : null),
    ...items.map((c) => h('tr', {},
      h('td', {}, h('div', { class: 'name' }, c.name), c.context ? h('div', { class: 'sub mono' }, c.context) : null),
      h('td', { class: 'mono col-hide' }, c.server || '—'),
      h('td', {}, c.active ? tag('Active', 'tag-ok') : h('span', { class: 'sub' }, 'Saved')),
      admin ? h('td', { class: 'col-act' },
        !c.active ? small('Use', '', () => selectClusterContext(c.id)) : null,
        ' ',
        small('Delete', 'btn-danger-text', () => deleteContextDialog(c))) : null)),
  ];

  return h('section', {},
    sectionHead('Cluster contexts', 'Switch kubectl and Helm between the local control plane and saved remote kubeconfigs (mode 0600).',
      admin ? small('Add kubeconfig…', 'btn-primary', addContextDialog) : null),
    h('dl', { class: 'facts' }, row('Active target', activeLabel)),
    h('table', {},
      h('thead', {}, h('tr', {}, th('Name'), th('API server', 'col-hide'), th('Status'), admin ? th('Action', 'col-act') : null)),
      h('tbody', {}, rows)));
}

function renderSnapshotsSection(snapData, admin, small) {
  const snaps = snapData.snapshots || [];
  return h('section', {},
    sectionHead('etcd snapshots', 'Local backups managed via k3s etcd-snapshot.',
      admin && snapData.supported ? small('Take snapshot…', 'btn-primary', createSnapshotDialog) : null),
    snapData.error
      ? listNotice(snapData)
      : !snapData.supported
        ? h('div', { class: 'notice' }, snapData.reason || 'etcd snapshots are not supported on this cluster.')
        : snaps.length === 0
          ? emptyText('No etcd snapshots found.')
          : h('table', {},
            h('thead', {}, h('tr', {}, th('Name'), th('Size', 'col-hide'), th('Node', 'col-hide'), th('Created', 'col-hide'), admin ? th('Action', 'col-act') : null)),
            h('tbody', {}, snaps.map((sn) => h('tr', {},
              h('td', {}, h('div', { class: 'name mono' }, sn.name), sn.location ? h('div', { class: 'sub mono' }, sn.location) : null),
              h('td', { class: 'num col-hide' }, formatBytes(sn.size)),
              h('td', { class: 'col-hide' }, sn.node || '—'),
              h('td', { class: 'sub num col-hide' }, ageOf(sn.created)),
              admin ? h('td', { class: 'col-act' }, small('Delete', 'btn-danger-text', () => deleteSnapshotDialog(sn))) : null)))));
}

async function selectClusterContext(id) {
  const result = await api('POST', '/api/cluster/contexts/select', { id: id || 'local' });
  if (!result.ok) {
    messageDialog('Context switch failed', result.data.error);
    return;
  }
  loadServerLine();
  refreshNow();
}

function addContextDialog() {
  const name = h('input', { class: 'input', placeholder: 'prod-eu (optional)', autocomplete: 'off' });
  const ctxName = h('input', { class: 'input mono', placeholder: 'optional context override', autocomplete: 'off' });
  const fileInput = h('input', { type: 'file', accept: '.yaml,.yml,.conf,.kubeconfig,text/plain' });
  const kubeconfig = h('textarea', { class: 'input mono', rows: '8', placeholder: 'apiVersion: v1\nkind: Config\nclusters: ...', required: '' });

  fileInput.addEventListener('change', async () => {
    const file = fileInput.files && fileInput.files[0];
    if (!file) return;
    kubeconfig.value = await file.text();
    if (!name.value.trim()) name.value = file.name.replace(/\.(ya?ml|conf|kubeconfig)$/i, '');
  });

  openDialog({
    title: 'Add remote kubeconfig context',
    wide: true,
    body: [
      h('p', {}, 'Stored on the control plane host with mode 0600 and never returned via the API. Client-side exec plugins are refused for security.'),
      field('Display name', name),
      field('Load from file (optional)', fileInput),
      field('kubeconfig YAML / JSON', kubeconfig),
      field('Context name (optional)', ctxName, 'Uses current-context from the kubeconfig when empty.'),
    ],
    submitLabel: 'Save context',
    onSubmit: async () => {
      const result = await api('POST', '/api/cluster/contexts', {
        name: name.value.trim(),
        kubeconfig: kubeconfig.value,
        context: ctxName.value.trim(),
      });
      return result.ok ? null : result.data.error;
    },
  });
}

function deleteContextDialog(c) {
  confirmDialog({
    title: 'Delete context "' + c.name + '"?',
    message: 'Removes the saved kubeconfig file from this server. If it is currently active, operations switch back to Local cluster.',
    confirmLabel: 'Delete context',
    onConfirm: () => api('DELETE', '/api/cluster/contexts/' + encodeURIComponent(c.id)),
  });
}

function createSnapshotDialog() {
  const name = h('input', { class: 'input mono', placeholder: 'manual-backup (optional)', autocomplete: 'off' });
  openDialog({
    title: 'Take etcd snapshot',
    body: [
      field('Snapshot name (optional)', name, 'k3s adds a timestamp automatically when empty.'),
      previewBlock('etcd-snapshot-save', {}),
    ],
    submitLabel: 'Save snapshot',
    onSubmit: async () => {
      const result = await api('POST', '/api/cluster/snapshots', { name: name.value.trim() });
      return result.ok ? resultNodes(result) : result.data.error;
    },
  });
}

function deleteSnapshotDialog(sn) {
  confirmDialog({
    title: 'Delete snapshot "' + sn.name + '"?',
    message: 'Deletes the etcd snapshot from local cluster backup storage.',
    confirmLabel: 'Delete snapshot',
    preview: previewBlock('etcd-snapshot-delete', { name: sn.name }),
    onConfirm: () => api('DELETE', '/api/cluster/snapshots/' + encodeURIComponent(sn.name)),
  });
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
      traefik.checked = false;
      traefik.disabled = true;
    } else {
      lxc.disabled = false;
      lxc.checked = !s.caddy_running;
      traefik.disabled = false;
      traefik.checked = !s.caddy_running;
    }
  };
  publicServer.addEventListener('change', syncMode);
  syncMode();

  openDialog({
    title: 'Install k3s',
    wide: true,
    body: [
      h('p', {}, 'Downloads and installs the single-binary k3s server and enables it as a systemd service.'),
      check(publicServer, 'Public server / cloud VPS (accessible over the internet, enables WireGuard, disables Traefik for Caddy)'),
      caddyNote,
      field('Control plane IP address', ip, 'The address workers and your laptop will connect to.'),
      extBox,
      domainBox,
      field('k3s version', version),
      check(lxc, 'Proxmox LXC container mode (enables KubeletInUserNamespace + /dev/kmsg symlink)'),
      check(traefik, 'Install bundled Traefik ingress controller (uses ports 80 and 443)'),
      portsNote,
      previewBlock('install', { version: s.default_version || '' }),
    ].filter(Boolean),
    submitLabel: 'Install k3s',
    onSubmit: async () => {
      runTask('Installing k3s', '/api/cluster/install', {
        public_server: publicServer.checked,
        control_plane_ip: ip.value.trim(),
        external_ip: externalIP.value.trim(),
        domain: domain.value.trim(),
        version: version.value.trim(),
        lxc: lxc.checked,
        disable_traefik: !traefik.checked,
      });
      return null;
    },
  });
}

function serviceDialog(action) {
  confirmDialog({
    title: action === 'restart' ? 'Restart k3s?' : action === 'stop' ? 'Stop k3s?' : 'Start k3s?',
    danger: action !== 'start',
    message: action === 'stop'
      ? 'Stops the k3s control plane service. Pods on worker nodes keep running, though no changes can be scheduled while k3s is stopped.'
      : action === 'restart'
        ? 'Restarts the k3s systemd service. Running pods stay alive.'
        : 'Starts the k3s systemd service.',
    confirmLabel: action[0].toUpperCase() + action.slice(1),
    preview: previewBlock('service', { action }),
    onConfirm: () => api('POST', '/api/cluster/service', { action }),
  });
}

function upgradeDialog(s) {
  const version = h('input', { class: 'input mono', value: s.default_version || '', required: '' });
  openDialog({
    title: 'Upgrade k3s',
    body: [
      h('p', {}, 'Current version: ' + (s.version || 'unknown')),
      field('Target k3s version', version, 'Runs the k3s installer with INSTALL_K3S_VERSION.'),
      previewBlock('upgrade', { version: s.default_version || '<version>' }),
    ],
    submitLabel: 'Upgrade',
    onSubmit: async () => {
      const v = version.value.trim();
      if (!v) return 'Enter a k3s version.';
      runTask('Upgrading k3s', '/api/cluster/upgrade', { version: v });
      return null;
    },
  });
}

function tokenDialog() {
  const password = h('input', { class: 'input', type: 'password', autocomplete: 'current-password', required: '' });
  openDialog({
    title: 'Cluster join token',
    body: [
      h('p', {}, 'Grants worker nodes permission to join this cluster. Keep it secret.'),
      field('Password', password, 'Enter your password again to read /var/lib/rancher/k3s/server/node-token.'),
    ],
    submitLabel: 'Reveal token',
    onSubmit: async () => {
      const pw = password.value;
      password.value = '';
      const result = await api('POST', '/api/cluster/token', { password: pw });
      if (!result.ok) return result.data.error;
      return [
        ranBlock(result),
        h('pre', { class: 'log log-short mono' }, result.data.output),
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
