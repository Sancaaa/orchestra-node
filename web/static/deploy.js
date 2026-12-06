'use strict';

// Deploy page: form + live YAML manifest builder, validate (--dry-run=server),
// and apply. Loaded after app.js via <script defer>.

async function loadDeploy() {
  const [status, nodes, namespaces, configmaps, secrets] = await Promise.all([
    fetchJSON('/api/status'), fetchJSON('/api/nodes'), fetchJSON('/api/namespaces'),
    fetchJSON('/api/configmaps?namespace=all'), fetchJSON('/api/secrets?namespace=all'),
  ]);
  return { status, nodes, namespaces, configmaps, secrets };
}

// The Deployment, and the Service / Ingress it needs, as YAML text. A plain
// function of the form's values (v), so it is easy to read and to check by hand.
function buildManifest(v) {
  const out = [];
  const add = (indent, text) => out.push(' '.repeat(indent) + text);

  add(0, 'apiVersion: apps/v1');
  add(0, 'kind: Deployment');
  add(0, 'metadata:');
  add(2, 'name: ' + v.name);
  add(2, 'namespace: ' + v.namespace);
  add(2, 'labels:');
  add(4, 'app: ' + v.name);
  add(0, 'spec:');
  add(2, 'replicas: ' + v.replicas);
  if (v.volume) {
    // A local-path volume lives on one node and can be used by one pod at a time
    // (ReadWriteOnce). The default rolling update starts the new pod before it
    // stops the old one, and the new one would wait for the volume forever.
    add(2, 'strategy:');
    add(4, 'type: Recreate');
  }
  add(2, 'selector:');
  add(4, 'matchLabels:');
  add(6, 'app: ' + v.name);
  add(2, 'template:');
  add(4, 'metadata:');
  add(6, 'labels:');
  add(8, 'app: ' + v.name);
  add(4, 'spec:');

  if (v.nodes.length || v.antiAffinity) {
    add(6, 'affinity:');
    if (v.nodes.length) {
      add(8, 'nodeAffinity:');
      add(10, 'requiredDuringSchedulingIgnoredDuringExecution:');
      add(12, 'nodeSelectorTerms:');
      add(12, '- matchExpressions:');
      add(14, '- key: kubernetes.io/hostname');
      add(16, 'operator: In');
      add(16, 'values:');
      for (const node of v.nodes) add(18, '- ' + node);
    }
    if (v.antiAffinity) {
      add(8, 'podAntiAffinity:');
      add(10, 'preferredDuringSchedulingIgnoredDuringExecution:');
      add(10, '- weight: 100');
      add(12, 'podAffinityTerm:');
      add(14, 'labelSelector:');
      add(16, 'matchLabels:');
      add(18, 'app: ' + v.name);
      add(14, 'topologyKey: kubernetes.io/hostname');
    }
  }

  if (v.tolerate) {
    add(6, 'tolerations:');
    for (const key of ['node.kubernetes.io/not-ready', 'node.kubernetes.io/unreachable']) {
      add(6, '- key: "' + key + '"');
      add(8, 'operator: "Exists"');
      add(8, 'effect: "NoExecute"');
      add(8, 'tolerationSeconds: ' + v.tolerationSeconds);
    }
  }

  add(6, 'containers:');
  add(6, '- name: ' + v.name);
  add(8, 'image: ' + v.image);
  if (v.configMap || v.secret) {
    // envFrom: every key of the ConfigMap or Secret becomes an environment variable.
    add(8, 'envFrom:');
    if (v.configMap) {
      add(8, '- configMapRef:');
      add(12, 'name: ' + v.configMap);
    }
    if (v.secret) {
      add(8, '- secretRef:');
      add(12, 'name: ' + v.secret);
    }
  }
  if (v.resources) {
    // requests is what the scheduler reserves on a node (too much: Pending);
    // limits is the most the container may use (more memory: it is killed, OOMKilled).
    add(8, 'resources:');
    add(10, 'requests:');
    add(12, 'cpu: "' + v.cpuRequest + '"');
    add(12, 'memory: "' + v.memoryRequest + '"');
    add(10, 'limits:');
    add(12, 'cpu: "' + v.cpuLimit + '"');
    add(12, 'memory: "' + v.memoryLimit + '"');
  }
  if (v.port > 0) {
    add(8, 'ports:');
    add(8, '- containerPort: ' + v.port);
    if (v.mode === 'hostport') add(10, 'hostPort: ' + v.exposePort);
    add(10, 'name: http');
  }
  if (v.probes && v.port > 0) {
    // Readiness takes a pod out of the Service when it stops answering; liveness
    // restarts it. The first is what keeps traffic away from a dead node's pods.
    add(8, 'readinessProbe:');
    add(10, 'httpGet:');
    add(12, 'path: ' + v.probePath);
    add(12, 'port: ' + v.port);
    add(10, 'initialDelaySeconds: 2');
    add(10, 'periodSeconds: ' + v.probePeriod);
    add(10, 'timeoutSeconds: 1');
    add(10, 'failureThreshold: ' + v.probeFailures);
    add(8, 'livenessProbe:');
    add(10, 'httpGet:');
    add(12, 'path: ' + v.probePath);
    add(12, 'port: ' + v.port);
    add(10, 'initialDelaySeconds: 5');
    add(10, 'periodSeconds: 5');
    add(10, 'timeoutSeconds: 2');
    add(10, 'failureThreshold: 3');
  }

  if (v.volume) {
    add(8, 'volumeMounts:');
    add(8, '- name: data');
    add(10, 'mountPath: ' + v.volumePath);
    add(6, 'volumes:');
    add(6, '- name: data');
    add(8, 'persistentVolumeClaim:');
    add(10, 'claimName: ' + v.name + '-data');
    add(0, '---');
    add(0, 'apiVersion: v1');
    add(0, 'kind: PersistentVolumeClaim');
    add(0, 'metadata:');
    add(2, 'name: ' + v.name + '-data');
    add(2, 'namespace: ' + v.namespace);
    add(2, 'labels:');
    add(4, 'app: ' + v.name);
    add(0, 'spec:');
    add(2, 'accessModes:');
    add(2, '- ReadWriteOnce');
    add(2, 'storageClassName: local-path');
    add(2, 'resources:');
    add(4, 'requests:');
    add(6, 'storage: ' + v.volumeSize);
  }

  const retry = v.mode === 'ingress' && v.retry;
  const serviceDoc = (type, port, annotation, nodePort) => {
    add(0, '---');
    add(0, 'apiVersion: v1');
    add(0, 'kind: Service');
    add(0, 'metadata:');
    add(2, 'name: ' + v.name + '-svc');
    add(2, 'namespace: ' + v.namespace);
    add(2, 'labels:');
    add(4, 'app: ' + v.name);
    if (annotation) {
      add(2, 'annotations:');
      add(4, annotation);
    }
    add(0, 'spec:');
    add(2, 'type: ' + type);
    add(2, 'selector:');
    add(4, 'app: ' + v.name);
    add(2, 'ports:');
    add(2, '- port: ' + port);
    add(4, 'targetPort: ' + v.port);
    if (nodePort >= 30000 && nodePort <= 32767) add(4, 'nodePort: ' + nodePort);
    add(4, 'name: http');
  };

  if (v.mode === 'nodeport' && v.port > 0) {
    serviceDoc('NodePort', v.port, null, v.nodePort);
  }

  if (v.mode === 'loadbalancer' && v.port > 0) {
    serviceDoc('LoadBalancer', v.exposePort);
  }

  if (v.mode === 'ingress' && v.port > 0) {
    serviceDoc('ClusterIP', v.port,
      retry ? 'traefik.ingress.kubernetes.io/service.serverstransport: ' + v.namespace + '-' + v.name + '-transport@kubernetescrd' : null);
    if (retry) {
      // A dead node is noticed slowly. These make Traefik give up on a pod after one
      // second and try another, so the browser does not hang meanwhile.
      add(0, '---');
      add(0, 'apiVersion: traefik.io/v1alpha1');
      add(0, 'kind: ServersTransport');
      add(0, 'metadata:');
      add(2, 'name: ' + v.name + '-transport');
      add(2, 'namespace: ' + v.namespace);
      add(0, 'spec:');
      add(2, 'forwardingTimeouts:');
      add(4, 'dialTimeout: 1s');
      add(4, 'responseHeaderTimeout: 2s');
      add(0, '---');
      add(0, 'apiVersion: traefik.io/v1alpha1');
      add(0, 'kind: Middleware');
      add(0, 'metadata:');
      add(2, 'name: ' + v.name + '-retry');
      add(2, 'namespace: ' + v.namespace);
      add(2, 'labels:');
      add(4, 'app: ' + v.name);
      add(0, 'spec:');
      add(2, 'retry:');
      add(4, 'attempts: 3');
      add(4, 'initialInterval: 100ms');
    }
    add(0, '---');
    add(0, 'apiVersion: networking.k8s.io/v1');
    add(0, 'kind: Ingress');
    add(0, 'metadata:');
    add(2, 'name: ' + v.name + '-ingress');
    add(2, 'namespace: ' + v.namespace);
    add(2, 'labels:');
    add(4, 'app: ' + v.name);
    if (retry) {
      add(2, 'annotations:');
      add(4, 'traefik.ingress.kubernetes.io/router.middlewares: ' + v.namespace + '-' + v.name + '-retry@kubernetescrd');
    }
    add(0, 'spec:');
    add(2, 'rules:');
    add(2, '- host: ' + v.domain);
    add(4, 'http:');
    add(6, 'paths:');
    add(6, '- path: /');
    add(8, 'pathType: Prefix');
    add(8, 'backend:');
    add(10, 'service:');
    add(12, 'name: ' + v.name + '-svc');
    add(12, 'port:');
    add(14, 'number: ' + v.port);
  }

  return out.join('\n') + '\n';
}

function renderDeploy(d) {
  const head = pageHead('Deploy', 'Create a workload from a form, or paste your own manifest. Validate checks syntax and schema, Diff preview shows live changes, and guardrails flag risky specs.');
  const hand = byHand([], ['kubectl apply -f app-1.yaml', 'kubectl apply -f app-1.yaml --dry-run=server',
    'kubectl diff -f app-1.yaml', 'kubectl delete -f app-1.yaml']);
  if (d.nodes.error) return [head, hand, listNotice(d.nodes)];
  const status = d.status;
  const nodes = d.nodes.items;
  const namespaces = d.namespaces.items;
  const configMaps = (d.configmaps && d.configmaps.items) || [];
  const secrets = (d.secrets && d.secrets.items) || [];

  const c = {
    name: h('input', { class: 'input mono', value: 'app-1', autocomplete: 'off' }),
    namespace: h('select', { class: 'input' }, namespaces.map((n) => h('option', { value: n.name }, n.name))),
    image: h('input', { class: 'input mono', value: 'nginx:alpine', autocomplete: 'off' }),
    replicas: h('input', { class: 'input', type: 'number', min: '1', max: '100', value: '2' }),
    port: h('input', { class: 'input', type: 'number', min: '1', max: '65535', value: '80' }),
    mode: h('select', { class: 'input' },
      h('option', { value: 'nodeport' }, 'NodePort service (for Caddy)'),
      h('option', { value: 'hostport' }, 'Host port (hostPort)'),
      h('option', { value: 'loadbalancer' }, 'LoadBalancer service'),
      h('option', { value: 'ingress' }, 'Ingress (domain name, Traefik)'),
      h('option', { value: 'none' }, 'Inside the cluster only')),
    nodePort: h('input', { class: 'input', type: 'number', min: '30000', max: '32767', value: '30080', placeholder: '30000–32767 (empty: automatic)' }),
    // Port 80 is taken by Traefik while it is on, so start from another one.
    exposePort: h('input', { class: 'input', type: 'number', min: '1', max: '65535', value: status.traefik_enabled ? '8088' : '80' }),
    domain: h('input', { class: 'input', value: 'myapp.local', autocomplete: 'off' }),
    retry: h('input', { type: 'checkbox', checked: '' }),
    configMap: h('select', { class: 'input' }),
    secret: h('select', { class: 'input' }),
    resources: h('input', { type: 'checkbox', checked: '' }),
    cpuRequest: h('input', { class: 'input mono', value: '100m', autocomplete: 'off' }),
    memoryRequest: h('input', { class: 'input mono', value: '128Mi', autocomplete: 'off' }),
    cpuLimit: h('input', { class: 'input mono', value: '500m', autocomplete: 'off' }),
    memoryLimit: h('input', { class: 'input mono', value: '256Mi', autocomplete: 'off' }),
    volume: h('input', { type: 'checkbox' }),
    volumeSize: h('input', { class: 'input mono', value: '1Gi', autocomplete: 'off' }),
    volumePath: h('input', { class: 'input mono', value: '/data', autocomplete: 'off' }),
    antiAffinity: h('input', { type: 'checkbox', checked: '' }),
    probes: h('input', { type: 'checkbox', checked: '' }),
    probePath: h('input', { class: 'input mono', value: '/' }),
    probePeriod: h('input', { class: 'input', type: 'number', min: '1', max: '60', value: '2' }),
    probeFailures: h('input', { class: 'input', type: 'number', min: '1', max: '10', value: '2' }),
    tolerate: h('input', { type: 'checkbox', checked: '' }),
    tolerationSeconds: h('input', { class: 'input', type: 'number', min: '1', max: '600', value: '10' }),
  };
  if (namespaces.some((n) => n.name === 'default')) c.namespace.value = 'default';

  // A pod can only use a ConfigMap or Secret of its own namespace, so the two
  // lists follow the namespace chosen above.
  const fillConfigChoices = () => {
    const ns = c.namespace.value;
    const fill = (select, items, none) => {
      const keep = select.value;
      select.replaceChildren(h('option', { value: '' }, none),
        items.filter((i) => i.namespace === ns).map((i) => h('option', { value: i.name }, i.name + ' (' + i.keys.length + ' keys)')));
      select.value = keep;
      if (select.value !== keep) select.value = '';
    };
    fill(c.configMap, configMaps, 'No ConfigMap');
    // Kubernetes keeps its own Secrets (service account tokens, Helm releases):
    // only the plain ones you made are offered.
    fill(c.secret, secrets.filter((s) => s.type === 'Opaque'), 'No Secret');
  };
  fillConfigChoices();

  // One box per node. By default the workers are ticked, or the only node there is.
  const nodeBoxes = nodes.map((n) => {
    const isControl = n.roles.some((r) => r === 'control-plane' || r === 'master');
    const box = h('input', { type: 'checkbox', value: n.name });
    box.checked = !isControl || nodes.length === 1;
    return { node: n, box };
  });
  const nodeList = h('div', { class: 'choices' }, nodeBoxes.length === 0
    ? h('div', { class: 'sub' }, 'No nodes.')
    : nodeBoxes.map(({ node, box }) => check(box, [
      node.name, h('span', { class: 'sub num' }, node.internal_ip), h('span', { class: 'sub' }, node.ready ? '' : 'not ready'),
    ])));

  const modeHint = h('p', { class: 'sub' });
  const volumeHint = h('p', { class: 'sub warn' });
  const yaml = h('textarea', { class: 'editor', spellcheck: 'false', 'aria-label': 'Manifest' });
  const applyPreview = h('div');

  // The groups that only make sense for some choices.
  const nodePortBox = field('NodePort (30000–32767)', c.nodePort, 'Leave empty to let Kubernetes pick a port.');
  const exposeBox = field('Port on the nodes', c.exposePort);
  const traefikOffNotice = h('div', { class: 'notice' },
    'Traefik is off (ports 80 and 443 are free for Caddy). Use a NodePort service and point Caddy at it instead.',
    button('Use NodePort', 'btn btn-small', () => { c.mode.value = 'nodeport'; update(); }));
  const domainBox = h('div', {},
    status.traefik_enabled ? null : traefikOffNotice,
    field('Domain name', c.domain, 'Point it at a node in the hosts file of the computer you browse from.'),
    check(c.retry, 'Fast failover: Traefik gives up on a dead pod after 1 second and tries another'));
  const resourceBox = h('div', { class: 'option-body' },
    h('div', { class: 'row' }, field('CPU request', c.cpuRequest), field('CPU limit', c.cpuLimit)),
    h('div', { class: 'row' }, field('Memory request', c.memoryRequest), field('Memory limit', c.memoryLimit)),
    h('p', { class: 'sub' }, 'CPU in millicores (1000m is one core), memory in Mi or Gi.'));
  const volumeBox = h('div', { class: 'option-body' },
    h('div', { class: 'row' }, field('Size', c.volumeSize), field('Mounted at', c.volumePath)),
    volumeHint);
  const probeBox = h('div', { class: 'option-body' },
    h('div', { class: 'row three' }, field('Path', c.probePath), field('Every (s)', c.probePeriod), field('Failures', c.probeFailures)));
  const tolerationBox = h('div', { class: 'option-body' },
    h('div', { class: 'row' },
      field('Seconds', c.tolerationSeconds),
      h('div', { class: 'field' }, h('span', {}, 'Presets'),
        h('div', { class: 'manifest-actions' },
          [10, 30, 300].map((s) => button(s + 's', 'btn btn-small', () => { c.tolerationSeconds.value = String(s); update(); }))))));

  const values = () => ({
    name: c.name.value.trim() || 'app-1',
    namespace: c.namespace.value || 'default',
    image: c.image.value.trim() || 'nginx:alpine',
    replicas: Math.max(1, Math.min(100, parseInt(c.replicas.value, 10) || 1)),
    port: parseInt(c.port.value, 10) || 0,
    mode: c.mode.value,
    nodePort: parseInt(c.nodePort.value, 10) || 0,
    exposePort: parseInt(c.exposePort.value, 10) || parseInt(c.port.value, 10) || 80,
    domain: c.domain.value.trim() || 'myapp.local',
    retry: c.retry.checked,
    configMap: c.configMap.value,
    secret: c.secret.value,
    resources: c.resources.checked,
    cpuRequest: c.cpuRequest.value.trim() || '100m',
    memoryRequest: c.memoryRequest.value.trim() || '128Mi',
    cpuLimit: c.cpuLimit.value.trim() || '500m',
    memoryLimit: c.memoryLimit.value.trim() || '256Mi',
    volume: c.volume.checked,
    volumeSize: c.volumeSize.value.trim() || '1Gi',
    volumePath: c.volumePath.value.trim() || '/data',
    nodes: nodeBoxes.filter((b) => b.box.checked).map((b) => b.node.name),
    antiAffinity: c.antiAffinity.checked,
    probes: c.probes.checked,
    probePath: c.probePath.value.trim() || '/',
    probePeriod: parseInt(c.probePeriod.value, 10) || 2,
    probeFailures: parseInt(c.probeFailures.value, 10) || 2,
    tolerate: c.tolerate.checked,
    tolerationSeconds: parseInt(c.tolerationSeconds.value, 10) || 10,
  });

  // Every change of the form rewrites the manifest. (Editing the manifest by hand
  // is fine, until the next change of the form.)
  const update = () => {
    const v = values();
    nodePortBox.hidden = v.mode !== 'nodeport';
    exposeBox.hidden = !(v.mode === 'hostport' || v.mode === 'loadbalancer');
    domainBox.hidden = v.mode !== 'ingress';
    resourceBox.hidden = !v.resources;
    volumeBox.hidden = !v.volume;
    probeBox.hidden = !v.probes;
    tolerationBox.hidden = !v.tolerate;
    const np = v.nodePort >= 30000 && v.nodePort <= 32767 ? v.nodePort : '<nodePort>';
    const hints = {
      nodeport: 'Opens a NodePort on every node. On a VPS with Caddy, route a domain to it: app.example.com { reverse_proxy 127.0.0.1:' + np + ' }.',
      hostport: 'Binds the port on the node itself, like docker -p. Browse to http://[node address]:' + v.exposePort + '.',
      loadbalancer: 'The k3s load balancer opens port ' + v.exposePort + ' on every node and sends it to port ' + v.port + ' of the pods.'
        + (v.exposePort === 80 && status.traefik_enabled ? ' Traefik is on and already uses port 80: pick another port, or turn Traefik off in Cluster.' : ''),
      ingress: 'Traefik routes http://' + v.domain + ' to the pods. It needs Traefik to be on' + (status.traefik_enabled ? '.' : ', and it is off.'),
      none: 'Other pods can reach it, nothing outside the cluster can.',
    };
    modeHint.textContent = hints[v.mode];
    volumeHint.textContent = v.replicas > 1
      ? 'A local-path volume is on one node and serves one pod: with ' + v.replicas + ' replicas only one starts. Use 1 replica for a database.'
      : '';
    yaml.value = buildManifest(v);
    applyPreview.replaceChildren(previewBlock('apply', { file: v.name + '.yaml' }) || '');
  };
  for (const control of [c.name, c.namespace, c.image, c.replicas, c.port, c.mode, c.nodePort, c.exposePort, c.domain, c.retry,
    c.configMap, c.secret, c.resources, c.cpuRequest, c.memoryRequest, c.cpuLimit, c.memoryLimit,
    c.volume, c.volumeSize, c.volumePath,
    c.antiAffinity, c.probes, c.probePath, c.probePeriod, c.probeFailures, c.tolerate, c.tolerationSeconds,
    ...nodeBoxes.map((b) => b.box)]) {
    control.addEventListener('input', update);
    control.addEventListener('change', update);
  }
  c.namespace.addEventListener('change', () => { fillConfigChoices(); update(); });

  const guardrailNodes = (gr) => {
    if (!gr) return null;
    if (gr.status === 'pass') {
      return h('p', { class: 'sub' }, dot('ok'), 'Guardrails passed.');
    }
    const isBlocked = gr.status === 'blocked';
    return h('div', { class: isBlocked ? 'notice danger-text' : 'notice' },
      dot(isBlocked ? 'bad' : 'warn'),
      isBlocked ? 'Blocked by manifest guardrails:' : 'Manifest guardrail warnings:',
      h('ul', { class: 'guardrail-list' }, (gr.items || []).map((item) => h('li', {}, item))));
  };

  const showApplyResult = (title, result, isDiff) => {
    const gr = result.data && result.data.guardrails;
    const output = result.ok ? result.data.output : result.data.error;
    const body = [
      guardrailNodes(gr),
      ranBlock(result),
      output
        ? h('pre', { class: 'log log-short' }, output)
        : h('p', { class: 'sub' }, isDiff ? 'No differences: the live cluster already matches this manifest.' : 'Done, with no output.'),
    ].filter(Boolean);
    openDialog({ title, body, submitLabel: 'Close', cancelLabel: null, wide: true, onSubmit: async () => null });
  };

  const confirmGuardrailsAndApply = (gr) => {
    const ack = h('input', { type: 'checkbox' });
    openDialog({
      title: 'Confirm guardrail warnings before deploy',
      danger: true,
      wide: true,
      body: [
        guardrailNodes(gr),
        check(ack, 'I understand these warnings and want to deploy this manifest anyway'),
        previewBlock('apply', { file: values().name + '.yaml' }),
      ].filter(Boolean),
      submitLabel: 'Deploy anyway',
      onSubmit: async () => {
        if (!ack.checked) return 'Tick the confirmation box before deploying.';
        const result = await api('POST', '/api/apply', {
          yaml: yaml.value,
          dry_run: false,
          acknowledged_warnings: gr.items || [],
        });
        if (!result.ok) return result.data.error;
        const output = result.data.output;
        return [
          guardrailNodes(result.data.guardrails),
          ranBlock(result),
          output ? h('pre', { class: 'log log-short' }, output) : h('p', { class: 'sub' }, 'Done, with no output.'),
        ].filter(Boolean);
      },
    });
  };

  const runApply = async ({ dryRun = false, diff = false } = {}) => {
    const result = await api('POST', '/api/apply', { yaml: yaml.value, dry_run: dryRun, diff });
    if (!dryRun && !diff && !result.ok && result.data && result.data.guardrails && result.data.guardrails.status === 'warning') {
      confirmGuardrailsAndApply(result.data.guardrails);
      return;
    }
    const title = diff
      ? (result.ok ? (result.data.has_changes ? 'Diff preview (changes pending)' : 'Diff preview (no changes)') : 'Diff preview failed')
      : (result.ok ? (dryRun ? 'The manifest is valid' : 'Deployed') : 'The cluster refused the manifest');
    showApplyResult(title, result, diff);
  };

  const form = h('div', {},
    h('h2', {}, 'Workload'),
    h('div', { class: 'row' }, field('Name', c.name), field('Namespace', c.namespace)),
    field('Image', c.image, 'For example nginx:alpine or redis:7.'),
    h('div', { class: 'row' }, field('Replicas', c.replicas), field('Container port', c.port)),
    h('h2', {}, 'Access'),
    field('How it is reached', c.mode),
    modeHint,
    nodePortBox,
    exposeBox,
    domainBox,
    h('h2', {}, 'Settings and resources'),
    h('div', { class: 'row' },
      field('Variables from a ConfigMap', c.configMap),
      field('Variables from a Secret', c.secret)),
    h('div', { class: 'sub' }, 'Every key becomes an environment variable of the container (envFrom). Make them on the Config page.'),
    h('div', { class: 'option' },
      check(c.resources, 'Reserve and limit CPU and memory'),
      h('p', { class: 'sub' }, 'A request bigger than any node leaves the pod Pending; a container above its memory limit is killed (OOMKilled).'),
      resourceBox),
    h('div', { class: 'option' },
      check(c.volume, 'Keep data in a volume'),
      h('p', { class: 'sub' }, 'A claim on k3s\'s local-path storage, mounted in the container. Its data survives the pod being deleted or replaced.'),
      volumeBox),
    h('h2', {}, 'Placement'),
    h('div', { class: 'sub' }, 'The pods may only run on the ticked nodes.'),
    nodeList,
    check(c.antiAffinity, 'Spread the pods over different nodes when possible'),
    h('h2', {}, 'Resilience'),
    h('div', { class: 'option' },
      check(c.probes, 'Health checks (readiness and liveness)'),
      h('p', { class: 'sub' }, 'A pod that stops answering is taken out of the Service, so no traffic goes to it.'),
      probeBox),
    h('div', { class: 'option' },
      check(c.tolerate, 'Move pods off a dead node quickly'),
      h('p', { class: 'sub' }, 'How long a pod waits on a node that is Not ready before it is moved. Kubernetes waits 300 seconds by default.'),
      tolerationBox));

  const preview = h('div', {},
    h('h2', {}, 'Manifest'),
    h('div', { class: 'sub' }, 'Changing the form rewrites this. You can also paste any manifest of your own and deploy it.'),
    yaml,
    applyPreview,
    h('div', { class: 'manifest-actions' },
      copyButton('Copy', () => yaml.value),
      iconButton('Download', ICON_DOWNLOAD, 'btn', () => downloadBlob(new Blob([yaml.value], { type: 'text/yaml' }), values().name + '.yaml')),
      button('Validate', 'btn', () => runApply({ dryRun: true })),
      button('Diff preview', 'btn', () => runApply({ diff: true })),
      iconButton('Deploy', ICON_DEPLOY, 'btn btn-primary', () => runApply())));

  update();
  return [head, hand, h('div', { class: 'deploy' }, form, preview)];
}
