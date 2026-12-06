'use strict';

// Helm page: list releases (`helm list -A`), inspect revision history, values
// and manifest, and perform safe upgrades/rollbacks when `helm` is installed.
// Loaded after app.js via <script defer>.

async function loadHelm() {
  const qs = nsFilter && nsFilter !== 'all' ? '?namespace=' + encodeURIComponent(nsFilter) : '';
  const [helm, namespaces] = await Promise.all([
    fetchJSON('/api/helm' + qs),
    fetchJSON('/api/namespaces'),
  ]);
  return { helm, namespaces };
}

function renderHelm(d) {
  const head = pageHead('Helm', 'Helm releases in this cluster: history, computed values, manifests, upgrades and rollbacks.');
  const hand = byHand([d.helm], [
    'helm list -A',
    'helm history <release> -n <namespace>',
    'helm get values <release> -n <namespace>',
    'helm rollback <release> <revision> -n <namespace>',
  ]);
  if (d.helm.error) return [head, hand, listNotice(d.helm)];

  if (!d.helm.installed) {
    return [
      head,
      hand,
      h('div', { class: 'notice' }, d.helm.message || 'helm CLI is not installed in PATH on this machine.'),
    ];
  }

  const releases = d.helm.releases || [];
  const rows = releases.map((rel) => {
    const ok = rel.status === 'deployed';
    const warn = rel.status && rel.status.startsWith('pending');
    return h('tr', {},
      h('td', {}, h('div', { class: 'name' }, rel.name), h('div', { class: 'sub' }, rel.namespace)),
      h('td', {}, h('div', { class: 'mono' }, rel.chart || '—'), rel.app_version ? h('div', { class: 'sub' }, 'app ' + rel.app_version) : null),
      h('td', {}, dot(ok ? 'ok' : warn ? 'warn' : 'bad'), rel.status || 'unknown'),
      h('td', { class: 'num col-hide' }, rel.revision || '—'),
      h('td', { class: 'sub num col-hide' }, rel.updated || '—'),
      h('td', { class: 'col-act' }, rowMenu(helmMenu(rel))));
  });

  return [
    head,
    hand,
    h('div', { class: 'toolbar' },
      namespaceSelect(d.namespaces.items || []),
      h('span', { class: 'pill' }, count(releases.length, 'release'))),
    releases.length === 0 ? emptyText('No Helm releases found.') : h('table', {},
      h('thead', {}, h('tr', {},
        th('Release'), th('Chart'), th('Status'),
        th('Rev', 'col-hide'), th('Updated', 'col-hide'), th('Action', 'col-act'))),
      h('tbody', {}, rows)),
  ];
}

function helmMenu(rel) {
  const base = '/api/helm/' + encodeURIComponent(rel.namespace) + '/' + encodeURIComponent(rel.name);
  const items = [
    { label: 'History', run: () => helmHistoryDialog(rel, base) },
  ];
  if (canOperate()) {
    items.push(
      { label: 'Values', run: () => helmTextDialog('Values · ' + rel.name, base + '/values') },
      { label: 'All values (--all)', run: () => helmTextDialog('All values · ' + rel.name, base + '/values?all=1') },
      { label: 'Manifest', run: () => helmTextDialog('Manifest · ' + rel.name, base + '/manifest') },
      { label: 'Upgrade…', run: () => helmUpgradeDialog(rel, base) },
      { label: 'Rollback…', run: () => helmRollbackDialog(rel, base, 0) },
    );
  }
  return items;
}

async function helmTextDialog(title, path) {
  const result = await api('GET', path);
  textDialog(title, result.ok ? (result.data.output || '(empty)') : result.data.error, result.data.commands);
}

async function helmHistoryDialog(rel, base) {
  const result = await api('GET', base + '/history');
  if (!result.ok) {
    textDialog('History · ' + rel.name, result.data.error, result.data.commands);
    return;
  }
  const items = result.data.items || [];
  const canOp = canOperate();
  const table = items.length === 0
    ? emptyText('No revisions found.')
    : h('table', {},
      h('thead', {}, h('tr', {}, th('Rev'), th('Status'), th('Chart'), th('Description'), canOp ? th('Action', 'col-act') : null)),
      h('tbody', {}, items.map((r) => h('tr', {},
        h('td', { class: 'num' }, String(r.revision)),
        h('td', {}, r.status || '—'),
        h('td', { class: 'mono' }, r.chart || '—', r.app_version ? h('div', { class: 'sub' }, 'app ' + r.app_version) : null),
        h('td', { class: 'sub' }, r.description || r.updated || '—'),
        canOp ? h('td', { class: 'col-act' }, button('Rollback…', 'btn btn-small', () => helmRollbackDialog(rel, base, r.revision))) : null))));

  openDialog({
    title: 'History · ' + rel.namespace + '/' + rel.name,
    body: [commandsBlock('Ran', result.data.commands), table],
    submitLabel: 'Close',
    cancelLabel: null,
    wide: true,
    onSubmit: async () => null,
  });
}

function helmRollbackDialog(rel, base, presetRev) {
  const rev = h('input', { class: 'input mono', type: 'number', min: '0', value: String(presetRev || 0) });
  openDialog({
    title: 'Rollback ' + rel.name + '?',
    danger: true,
    body: [
      h('p', {}, 'Roll back release "' + rel.name + '" in namespace "' + rel.namespace + '" to a previous revision.'),
      field('Revision (0 = previous)', rev, 'Leave as 0 to roll back one revision, or enter a specific revision number.'),
      previewBlock('helm-rollback', { namespace: rel.namespace, name: rel.name, revision: Number(rev.value) || 0 }),
    ],
    submitLabel: 'Rollback',
    onSubmit: async () => {
      const revision = Number(rev.value) || 0;
      const result = await api('POST', base + '/rollback', { revision });
      return result.ok ? resultNodes(result) : result.data.error;
    },
  });
}

function helmUpgradeDialog(rel, base) {
  const guessedChart = rel.chart ? rel.chart.replace(/-[0-9].*$/, '') : '';
  const chart = h('input', { class: 'input mono', value: guessedChart, placeholder: 'oci://... or repo/chart', required: '', autocomplete: 'off' });
  const version = h('input', { class: 'input mono', placeholder: 'optional (e.g. 1.2.3)', autocomplete: 'off' });
  const reuseValues = h('input', { type: 'checkbox', checked: '' });
  const valuesYAML = h('textarea', { class: 'input mono', rows: '6', placeholder: '# optional YAML overrides (-f -)\nreplicaCount: 2' });

  openDialog({
    title: 'Upgrade ' + rel.namespace + '/' + rel.name,
    wide: true,
    body: [
      field('Chart reference', chart, 'Installed chart: ' + (rel.chart || 'unknown') + '. Provide a chart path, repo/chart, or oci:// reference.'),
      field('Chart version (optional)', version),
      check(reuseValues, 'Reuse existing release values (--reuse-values)'),
      field('Values YAML overrides (optional)', valuesYAML, 'Sent safely over stdin (`-f -`); leave empty to keep existing or chart defaults.'),
      previewBlock('helm-upgrade', { namespace: rel.namespace, name: rel.name, chart: guessedChart || '<chart>' }),
    ],
    submitLabel: 'Run upgrade',
    onSubmit: async () => {
      const c = chart.value.trim();
      if (!c) return 'Enter a chart reference.';
      const result = await api('POST', base + '/upgrade', {
        chart: c,
        version: version.value.trim(),
        reuse_values: reuseValues.checked,
        values_yaml: valuesYAML.value,
      });
      return result.ok ? resultNodes(result) : result.data.error;
    },
  });
}
