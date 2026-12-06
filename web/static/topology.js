'use strict';

// Read-only Resource Topology view (K10): Ingress -> Service -> Workload / Pod -> PVC.
// Loaded after app.js via <script defer>.

async function loadTopology() {
  const [topoResp, namespaces] = await Promise.all([
    fetchJSON('/api/topology?namespace=' + encodeURIComponent(nsFilter)),
    fetchJSON('/api/namespaces'),
  ]);
  return { topoResp, namespaces };
}

function renderTopology(d) {
  const head = pageHead('Topology', 'Live resource wiring per namespace: Ingress → Service → Workload / Pod → PVC.');
  const hand = byHand([d.topoResp], ['kubectl get ing,svc,ep,deploy,sts,ds,pods,pvc -A']);
  if (d.topoResp.error) return [head, hand, listNotice(d.topoResp)];

  const topo = d.topoResp.topology || { ingresses: [], services: [], workloads: [], pods: [], claims: [] };
  const ingresses = topo.ingresses || [];
  const services = topo.services || [];
  const workloads = topo.workloads || [];
  const pods = topo.pods || [];
  const claims = topo.claims || [];

  const key = (ns, name) => ns + '/' + name;
  const svcMap = new Map(services.map((s) => [key(s.namespace, s.name), s]));
  const podMap = new Map(pods.map((p) => [key(p.namespace, p.name), p]));
  const pvcMap = new Map(claims.map((c) => [key(c.namespace, c.name), c]));

  // Detect routing, endpoint, and storage issues at a glance.
  const issues = [];
  for (const ing of ingresses) {
    for (const sName of ing.services || []) {
      const s = svcMap.get(key(ing.namespace, sName));
      if (!s) {
        issues.push('Ingress ' + ing.namespace + '/' + ing.name + ' routes to missing Service ' + sName + ' (502/503 risk).');
      } else if (s.type !== 'ExternalName' && s.ready_endpoints === 0) {
        issues.push('Ingress ' + ing.namespace + '/' + ing.name + ' → Service ' + sName + ' has 0 ready endpoints (502 risk).');
      }
    }
  }
  for (const s of services) {
    if (s.type !== 'ExternalName' && s.ready_endpoints === 0) {
      issues.push('Service ' + s.namespace + '/' + s.name + ' has 0 ready endpoints.');
    }
  }
  for (const c of claims) {
    if (c.status !== 'Bound') {
      issues.push('PVC ' + c.namespace + '/' + c.name + ' is ' + (c.status || 'Pending') + ' (unbound).');
    }
  }

  // Build adjacency graph for edges and interactive highlighting.
  const edges = [];
  const neighbors = new Map();
  const addEdge = (fromId, toId, bad) => {
    edges.push({ fromId, toId, bad: !!bad });
    if (!neighbors.has(fromId)) neighbors.set(fromId, new Set());
    if (!neighbors.has(toId)) neighbors.set(toId, new Set());
    neighbors.get(fromId).add(toId);
    neighbors.get(toId).add(fromId);
  };

  for (const ing of ingresses) {
    const fromId = 'ing:' + key(ing.namespace, ing.name);
    for (const sName of ing.services || []) {
      const svc = svcMap.get(key(ing.namespace, sName));
      if (svc) addEdge(fromId, 'svc:' + key(svc.namespace, svc.name), svc.type !== 'ExternalName' && svc.ready_endpoints === 0);
    }
  }
  for (const svc of services) {
    const fromId = 'svc:' + key(svc.namespace, svc.name);
    for (const pName of svc.pods || []) {
      const pod = podMap.get(key(svc.namespace, pName));
      if (pod) addEdge(fromId, 'pod:' + key(pod.namespace, pod.name), podState(pod) !== 'ok');
    }
  }
  for (const wl of workloads) {
    const fromId = 'wl:' + wl.kind + ':' + key(wl.namespace, wl.name);
    for (const pName of wl.pods || []) {
      const pod = podMap.get(key(wl.namespace, pName));
      if (pod) addEdge(fromId, 'pod:' + key(pod.namespace, pod.name), podState(pod) !== 'ok');
    }
  }
  for (const pod of pods) {
    const fromId = 'pod:' + key(pod.namespace, pod.name);
    for (const cName of pod.claims || []) {
      const pvc = pvcMap.get(key(pod.namespace, cName));
      if (pvc) addEdge(fromId, 'pvc:' + key(pvc.namespace, pvc.name), pvc.status !== 'Bound');
    }
  }

  const cardById = new Map();
  let selectedId = null;
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('class', 'topo-wires');
  const wireEls = [];

  const applyHighlight = (focusId) => {
    const active = focusId;
    if (!active) {
      for (const el of cardById.values()) el.classList.remove('is-dim', 'is-focus');
      for (const w of wireEls) w.el.classList.remove('is-dim', 'is-active');
      return;
    }
    const rel = neighbors.get(active) || new Set();
    for (const [id, el] of cardById.entries()) {
      const hit = id === active || rel.has(id);
      el.classList.toggle('is-focus', id === active);
      el.classList.toggle('is-dim', !hit);
    }
    for (const w of wireEls) {
      const hit = w.fromId === active || w.toId === active;
      w.el.classList.toggle('is-active', hit);
      w.el.classList.toggle('is-dim', !hit);
    }
  };

  const makeCard = (id, stateKind, title, metaLines) => {
    const card = h('button', { type: 'button', class: 'topo-card' + (stateKind && stateKind !== 'ok' ? ' is-' + stateKind : '') },
      h('div', { class: 'topo-card-head' }, dot(stateKind), h('span', { class: 'name' }, title)),
      ...metaLines.filter(Boolean).map((line) => h('div', { class: 'sub topo-meta' }, line)));
    card.addEventListener('mouseenter', () => { if (!selectedId) applyHighlight(id); });
    card.addEventListener('mouseleave', () => { if (!selectedId) applyHighlight(null); });
    card.addEventListener('click', () => {
      selectedId = selectedId === id ? null : id;
      applyHighlight(selectedId);
    });
    cardById.set(id, card);
    return card;
  };

  const col = (label, items) => h('div', { class: 'topo-col' },
    h('div', { class: 'topo-col-head' }, label, ' ', h('span', { class: 'pill' }, String(items.length))),
    items.length === 0 ? h('div', { class: 'sub topo-empty' }, 'None') : items);

  const ingCards = ingresses.map((ing) => {
    const broken = (ing.services || []).some((sName) => {
      const svc = svcMap.get(key(ing.namespace, sName));
      return !svc || (svc.type !== 'ExternalName' && svc.ready_endpoints === 0);
    });
    return makeCard('ing:' + key(ing.namespace, ing.name), broken ? 'warn' : 'ok', ing.name, [
      ing.namespace,
      (ing.hosts && ing.hosts.length) ? ing.hosts.join(', ') : 'default host',
      (ing.services && ing.services.length) ? '→ ' + ing.services.join(', ') : 'no backend service',
    ]);
  });

  const svcCards = services.map((s) => {
    const noEp = s.type !== 'ExternalName' && s.ready_endpoints === 0;
    return makeCard('svc:' + key(s.namespace, s.name), noEp ? 'bad' : 'ok', s.name, [
      s.namespace + ' · ' + (s.type || 'ClusterIP'),
      (s.ports && s.ports.length) ? s.ports.join(', ') : 'no ports',
      s.type === 'ExternalName' ? 'ExternalName' : (s.ready_endpoints + ' ready' + (s.not_ready_endpoints ? ' · ' + s.not_ready_endpoints + ' not ready' : '')),
    ]);
  });

  const wlAndPodCards = [
    ...workloads.map((w) => {
      const kind = w.ready === w.desired ? 'ok' : (w.ready === 0 ? 'bad' : 'warn');
      return makeCard('wl:' + w.kind + ':' + key(w.namespace, w.name), kind, w.name, [
        w.namespace + ' · ' + w.kind,
        'Ready ' + w.ready + ' / ' + w.desired,
      ]);
    }),
    ...pods.map((p) => {
      const st = podState(p);
      return makeCard('pod:' + key(p.namespace, p.name), st, p.name, [
        p.namespace + ' · pod',
        p.status + ' (' + p.ready + ')',
        p.ip ? p.ip + (p.node ? ' · ' + p.node : '') : p.node || '',
      ]);
    }),
  ];

  const pvcCards = claims.map((c) => makeCard('pvc:' + key(c.namespace, c.name), c.status === 'Bound' ? 'ok' : 'warn', c.name, [
    c.namespace + (c.storage_class ? ' · ' + c.storage_class : ''),
    (c.status || 'Pending') + (c.size ? ' · ' + c.size : ''),
  ]));

  const board = h('div', { class: 'topo-board' },
    svg,
    h('div', { class: 'topo-grid' },
      col('Ingresses', ingCards),
      col('Services', svcCards),
      col('Workloads & Pods', wlAndPodCards),
      col('PVCs', pvcCards)));

  const drawWires = () => {
    if (!board.isConnected) return;
    const rect = board.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0) return;
    svg.setAttribute('viewBox', '0 0 ' + rect.width + ' ' + rect.height);
    svg.setAttribute('width', String(rect.width));
    svg.setAttribute('height', String(rect.height));
    wireEls.length = 0;
    const frag = document.createDocumentFragment();
    for (const e of edges) {
      const fromEl = cardById.get(e.fromId);
      const toEl = cardById.get(e.toId);
      if (!fromEl || !toEl) continue;
      const a = fromEl.getBoundingClientRect();
      const b = toEl.getBoundingClientRect();
      const x1 = a.right - rect.left;
      const y1 = a.top + a.height / 2 - rect.top;
      const x2 = b.left - rect.left;
      const y2 = b.top + b.height / 2 - rect.top;
      const dx = Math.max(24, Math.abs(x2 - x1) * 0.45);
      const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
      path.setAttribute('d', `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`);
      path.setAttribute('class', 'topo-wire' + (e.bad ? ' is-bad' : ''));
      frag.appendChild(path);
      wireEls.push({ fromId: e.fromId, toId: e.toId, el: path });
    }
    svg.replaceChildren(frag);
    if (selectedId) applyHighlight(selectedId);
  };

  queueMicrotask(() => {
    drawWires();
    if (window.ResizeObserver) {
      const ro = new ResizeObserver(drawWires);
      ro.observe(board);
    }
  });

  const issueBox = issues.length > 0
    ? h('div', { class: 'notice' },
      dot('warn'),
      count(issues.length, 'topology issue') + ' detected:',
      h('ul', { class: 'guardrail-list' }, issues.map((msg) => h('li', {}, msg))))
    : null;

  const empty = ingresses.length === 0 && services.length === 0 && workloads.length === 0 && pods.length === 0 && claims.length === 0;

  return [
    head,
    hand,
    h('div', { class: 'toolbar' },
      namespaceSelect(d.namespaces.items || []),
      h('span', { class: 'pill' },
        count(ingresses.length, 'ingress') + ' · ' +
        count(services.length, 'service') + ' · ' +
        count(pods.length, 'pod') + ' · ' +
        count(claims.length, 'PVC'))),
    issueBox,
    empty ? emptyText('No resources in this namespace.') : board,
  ].filter(Boolean);
}
