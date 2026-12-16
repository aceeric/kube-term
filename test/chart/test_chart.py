#!/usr/bin/env python3
"""Render the kube-term chart for each case and check the result.

    python3 test/chart/test_chart.py            # renders with `helm template`
    HELMR=/path/to/helmr python3 ...            # or with a stand-in renderer

Each case: render (expecting success or a given error), validate the values
against values.schema.json, validate every object against the Kubernetes
schema (kubernetes_validate, if installed), check the case's expectations,
and feed the front container's rendered environment and files to the front's
own config loader (front: TestChartConfig) to check the front accepts them
and what it makes of them. The admission policies' CEL is evaluated with
celpy, if installed.

Needs: python3 with PyYAML and jsonschema; go (for the front check).
"""
import copy, json, os, re, subprocess, sys, tempfile
import yaml, jsonschema

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
CHART = os.path.join(ROOT, 'charts', 'kube-term')
HELMR = os.environ.get('HELMR')
try:
    import kubernetes_validate
except ImportError:
    kubernetes_validate = None
try:
    import celpy
except ImportError:
    celpy = None

SCHEMA = json.load(open(os.path.join(CHART, 'values.schema.json')))
DEFAULTS = yaml.safe_load(open(os.path.join(CHART, 'values.yaml')))
FAILURES = []


def merge(dst, src):
    for k, v in src.items():
        if isinstance(v, dict) and isinstance(dst.get(k), dict):
            merge(dst[k], v)
        elif v is None:
            dst.pop(k, None)
        else:
            dst[k] = v
    return dst


def render(values, name='kube-term', namespace='kube-term', notes=False):
    # JSON (valid YAML) quotes every string: Helm's YAML reads bare y, yes,
    # on, ... as booleans, which PyYAML would write unquoted.
    with tempfile.NamedTemporaryFile('w', suffix='.yaml', delete=False) as f:
        json.dump(values, f)
    if HELMR:
        # helm checks values.schema.json before rendering; so does this.
        errs = schema_errors(values)
        if errs:
            os.unlink(f.name)
            return None, ("Error: values don't meet the specifications of the schema(s) in the following chart(s):\nkube-term:\n"
                          + '\n'.join(f'- at {e}' for e in errs))
        cmd = [HELMR, '-chart', CHART, '-name', name, '-namespace', namespace, '-f', f.name] + (['-notes'] if notes else [])
    else:
        if notes:
            return '', None  # helm template doesn't render NOTES.txt
        cmd = ['helm', 'template', name, CHART, '-n', namespace, '-f', f.name]
    p = subprocess.run(cmd, capture_output=True, text=True)
    os.unlink(f.name)
    if p.returncode != 0:
        return None, p.stderr.strip()
    if notes:
        return p.stdout, None
    return [d for d in yaml.safe_load_all(p.stdout) if d], None


def schema_errors(values):
    """Schema errors as "'/json/path': message", like helm's."""
    merged = merge(copy.deepcopy(DEFAULTS), copy.deepcopy(values))
    return [f"'/{'/'.join(map(str, e.absolute_path))}': {e.message}"
            for e in jsonschema.Draft7Validator(SCHEMA).iter_errors(merged)]


class Case:
    def __init__(self, name, docs, values, namespace):
        self.name, self.docs, self.values, self.namespace = name, docs, values, namespace
        dep = next((d for d in docs if d['kind'] == 'Deployment'), None)
        self.fullname = dep['metadata']['name'] if dep else 'kube-term'

    def check(self, cond, msg):
        if not cond:
            FAILURES.append(f'{self.name}: {msg}')

    def all(self, kind):
        return [d for d in self.docs if d['kind'] == kind]

    def get(self, kind, name=None):
        for d in self.docs:
            if d['kind'] == kind and (name is None or d['metadata']['name'] == name):
                return d
        return None

    def deployment(self):
        return self.get('Deployment')

    def container(self, name):
        for c in self.deployment()['spec']['template']['spec']['containers']:
            if c['name'] == name:
                return c
        return None

    def env(self, container='front'):
        return {e['name']: e for e in self.container(container)['env']}

    def subjects(self, crb):
        o = self.get('ClusterRoleBinding', crb)
        return None if o is None else [(s['kind'], s['name']) for s in o['subjects']]

    def front_check(self):
        """The front container's env and files, through the front's loader."""
        dep = self.deployment()
        pod = dep['spec']['template']['spec']
        front = self.container('front')
        secrets = {s['metadata']['name']: s.get('stringData', {}) for s in self.all('Secret')}
        cms = {c['metadata']['name']: c.get('data', {}) for c in self.all('ConfigMap')}
        env = {}
        for e in front['env']:
            if 'value' in e:
                env[e['name']] = str(e['value'])
            elif 'secretKeyRef' in e.get('valueFrom', {}):
                r = e['valueFrom']['secretKeyRef']
                env[e['name']] = secrets.get(r['name'], {}).get(r['key'], 'value-from-an-existing-secret')
            elif 'fieldRef' in e.get('valueFrom', {}):
                env[e['name']] = {'metadata.namespace': self.namespace, 'metadata.name': 'front-pod',
                                  'metadata.uid': 'uid-1', 'spec.serviceAccountName': 'sa'}[e['valueFrom']['fieldRef']['fieldPath']]
        files = {}
        vols = {v['name']: v for v in pod['volumes']}
        for m in front.get('volumeMounts', []):
            v = vols[m['name']]
            if 'configMap' in v or 'secret' in v:
                data = cms.get(v['configMap']['name']) if 'configMap' in v else secrets.get(v['secret']['secretName'])
                if data is None:
                    continue  # not the chart's (an extra volume)
                items = (v.get('configMap') or v.get('secret')).get('items') or [{'key': k, 'path': k} for k in data]
                for it in items:
                    files[os.path.join(m['mountPath'], it['path'])] = data[it['key']]
        with tempfile.TemporaryDirectory() as d:
            inp, out = os.path.join(d, 'in.json'), os.path.join(d, 'out.json')
            json.dump({'env': env, 'files': files}, open(inp, 'w'))
            p = subprocess.run([FRONT_TEST, '-test.run', '^TestChartConfig$'], capture_output=True, text=True,
                               env=dict(os.environ, CHART_CONFIG=inp, CHART_CONFIG_OUT=out), cwd=os.path.join(ROOT, 'image', 'cmd'))
            if p.returncode != 0:
                self.check(False, f'front check failed: {p.stdout} {p.stderr}')
                return {}
            r = json.load(open(out))
        self.check('error' not in r, f"the front refuses the chart's configuration: {r.get('error')}")
        return r


FRONT_TEST = None


def build_front_test():
    global FRONT_TEST
    FRONT_TEST = os.path.join(tempfile.mkdtemp(), 'front.test')
    subprocess.run(['go', 'test', '-c', '-o', FRONT_TEST, '.'], cwd=os.path.join(ROOT, 'image', 'cmd'), check=True)


def pss_check(case):
    dep = case.deployment()
    if dep:
        spec = copy.deepcopy(dep['spec']['template']['spec'])
        # The installer's own extra containers aren't the chart's to judge.
        spec['initContainers'] = [c for c in spec.get('initContainers', []) if c['name'] != 'init']
        spec['containers'] = [c for c in spec['containers'] if c['name'] != 'sidecar']
        p = pss_restricted(spec)
        case.check(not p, f'Pod Security restricted: {p}')


def k8s_validate(case):
    if not kubernetes_validate:
        return
    for d in case.docs:
        if d['kind'] == 'HTTPRoute':
            continue
        try:
            kubernetes_validate.validate(d, '1.34', strict=True)
        except Exception as e:  # noqa
            case.check(False, f"{d['kind']}/{d['metadata']['name']}: {str(e)[:300]}")


def pss_restricted(spec):
    """Problems under Pod Security 'restricted' (the checks that apply here)."""
    probs = []
    psc = spec.get('securityContext', {})
    if spec.get('hostNetwork') or spec.get('hostPID') or spec.get('hostIPC'):
        probs.append('host namespaces')
    for v in spec.get('volumes', []):
        kinds = set(v) - {'name'}
        if not kinds <= {'configMap', 'secret', 'emptyDir', 'projected', 'downwardAPI', 'persistentVolumeClaim', 'ephemeral', 'csi'}:
            probs.append(f"volume {v['name']}: {kinds}")
    for c in spec.get('initContainers', []) + spec.get('containers', []):
        sc = c.get('securityContext', {})
        if sc.get('allowPrivilegeEscalation') is not False:
            probs.append(f"{c['name']}: allowPrivilegeEscalation")
        if 'ALL' not in sc.get('capabilities', {}).get('drop', []) or set(sc.get('capabilities', {}).get('add', [])) - {'NET_BIND_SERVICE'}:
            probs.append(f"{c['name']}: capabilities")
        if not (sc.get('runAsNonRoot', psc.get('runAsNonRoot')) is True) or sc.get('runAsUser', psc.get('runAsUser')) == 0:
            probs.append(f"{c['name']}: runAsNonRoot")
        if (sc.get('seccompProfile') or psc.get('seccompProfile') or {}).get('type') not in ('RuntimeDefault', 'Localhost'):
            probs.append(f"{c['name']}: seccomp")
        if sc.get('privileged') or c.get('ports') and any(p.get('hostPort') for p in c['ports']):
            probs.append(f"{c['name']}: privileged/hostPort")
    return probs


def labels_match(selector, labels):
    return all(labels.get(k) == v for k, v in selector.items())


# ---- admission policies (CEL) ------------------------------------------------

def vap_allows(case, policy, user, groups, namespace=None, obj=None):
    """None if the policy doesn't apply to this request, else True/False."""
    pol = case.get('ValidatingAdmissionPolicy', policy)
    env = celpy.Environment()
    req = {'userInfo': {'username': user, **({'groups': groups} if groups is not None else {})}}
    if namespace:
        req['namespace'] = namespace
    act = {'request': celpy.json_to_cel(req), 'object': celpy.json_to_cel(obj or {})}
    ev = lambda expr: env.program(env.compile(expr)).evaluate(act)
    for mc in pol['spec'].get('matchConditions', []):
        if not ev(mc['expression']):
            return None
    variables = {}
    for v in pol['spec'].get('variables', []):
        act['variables'] = celpy.json_to_cel({}) if not variables else act['variables']
        val = ev(v['expression'])
        variables[v['name']] = val
        act['variables'] = celpy.celtypes.MapType({celpy.celtypes.StringType(k): x for k, x in variables.items()})
    return all(bool(ev(v['expression'])) for v in pol['spec']['validations'])


def ns_obj(name, psa='baseline'):
    return {'metadata': {'name': name, 'labels': {'pod-security.kubernetes.io/enforce': psa}}}


# ---- cases ---------------------------------------------------------------------

ROUTE = {'parentRef': {'name': 'dtk-gateway', 'namespace': 'istio-ingress', 'sectionName': 'https'}}
OIDC = {'enabled': True, 'issuerUrl': 'https://idp.example/realms/r', 'clientId': 'kube-term'}


READ_VERBS = ['get', 'list', 'watch']


def check_read_rules(c, role):
    """Every rule of a read role: read verbs only, no * group, nothing
    dangerous in the core group, nothing but the expected keys."""
    for rule in role['rules']:
        name = role['metadata']['name']
        c.check(rule['verbs'] == READ_VERBS, f'{name}: verbs {rule["verbs"]}')
        c.check('*' not in rule['apiGroups'], f'{name}: * group')
        c.check('' not in rule['apiGroups'] or not any(x in ('*', 'secrets') or '/' in x for x in rule['resources']), f'{name}: core group')
        c.check(set(rule) <= {'apiGroups', 'resources', 'resourceNames', 'verbs'}, f'{name}: keys {set(rule)}')


def check_read_access(c, subjects, catalog=True, extra=False):
    """appDev's read roles: the static catalog and the extra rules, each bound
    to subjects, present as expected. Returns (catalog role, extra role)."""
    out = []
    for suffix, want in (('catalog', catalog), ('extra', extra)):
        name = f'{c.fullname}-appdev-read-{suffix}'
        role = c.get('ClusterRole', name)
        c.check((role is not None) == want, f'{name} rendered: {role is not None}')
        c.check((c.get('ClusterRoleBinding', name) is not None) == want, f'{name} binding rendered')
        if role is not None:
            check_read_rules(c, role)
            c.check(c.subjects(name) == subjects, f'{name} subjects {c.subjects(name)}')
        out.append(role)
    return out


def case_oidc_session(c):
    imp = c.get('ClusterRole', 'kube-term-front-impersonate')
    groups = [n for r in imp['rules'] if r['resources'] == ['groups'] for n in r['resourceNames']]
    users = [n for r in imp['rules'] if r['resources'] == ['users'] for n in r['resourceNames']]
    c.check(sorted(groups) == ['kube-term:auditors', 'kube-term:devops', 'kube-term:kube-term-app-dev'], f'impersonated groups {groups}')
    c.check(users == ['kube-term:session'], f'impersonated users {users}')
    c.check(all('resourceNames' in r or r['resources'] == ['userextras/kube-term.io/user'] for r in imp['rules']), 'an impersonation rule without names')
    c.check(c.subjects('kube-term-devops') == [('Group', 'kube-term:devops')], 'devops binding')
    for crb in ['kube-term-appdev-view', 'kube-term-appdev-cluster-read', 'kube-term-appdev-namespaces']:
        c.check(c.subjects(crb) == [('Group', 'kube-term:kube-term-app-dev')], f'{crb} subjects {c.subjects(crb)}')
    c.check(not any('auditors' in json.dumps(b['subjects']) for b in c.all('ClusterRoleBinding')), 'external role bound')
    dels = [r for r in c.all('ClusterRole') if r['metadata'].get('annotations', {}).get('kube-term.io/subject')]
    c.check(len(dels) == 1 and dels[0]['rules'][0]['resourceNames'] == ['appdev1', 'appdev2'], 'per-role delete rule')
    c.check(all(r.get('resourceNames') for cr in dels for r in cr['rules']), 'a delete rule without resourceNames')
    c.check(c.container('terminal') is None, 'a terminal container in per-session mode')
    catalog, _ = check_read_access(c, [('Group', 'kube-term:kube-term-app-dev')])
    cat_groups = [g for r in catalog['rules'] for g in r['apiGroups']]
    c.check(len(catalog['rules']) == 13 and 'gateway.networking.k8s.io' in cat_groups and 'elbv2.k8s.aws' in cat_groups, f'{len(catalog["rules"])} catalog rules')
    # Argo CD and Flux ship commented out (inline Helm values); Argo Rollouts doesn't.
    argo = [r['resources'] for r in catalog['rules'] if r['apiGroups'] == ['argoproj.io']]
    c.check(argo == [['rollouts', 'analysisruns', 'analysistemplates', 'clusteranalysistemplates', 'experiments']], f'argoproj.io rules {argo}')
    c.check(not any('fluxcd.io' in g for g in cat_groups), 'flux rules active')
    pod = c.deployment()['spec']['template']
    c.check(pod['spec']['serviceAccountName'] == 'kube-term-front', 'front SA')
    fl = pod['metadata']['labels']
    c.check(labels_match(c.deployment()['spec']['selector']['matchLabels'], fl), 'selector vs pod labels')
    for svc in c.all('Service'):
        c.check(labels_match(svc['spec']['selector'], fl), f"service {svc['metadata']['name']} misses the front")
    snp, fnp = c.get('NetworkPolicy', 'kube-term-session'), c.get('NetworkPolicy', 'kube-term-front')
    c.check(labels_match(snp['spec']['ingress'][0]['from'][0]['podSelector']['matchLabels'], fl), 'session policy misses the front')
    c.check(labels_match(fnp['spec']['podSelector']['matchLabels'], fl), 'front policy misses the front')
    c.check({p['port'] for r in fnp['spec']['ingress'] for p in r['ports']} == {8080, 6443}, 'front policy ports')
    c.check(c.get('ResourceQuota')['spec']['hard']['pods'] == '60', 'quota')
    c.check(c.get('ServiceAccount', 'kube-term-session')['automountServiceAccountToken'] is False, 'session SA token')
    c.check(c.get('HTTPRoute')['spec']['rules'][0]['matches'][0]['path']['value'] == '/terminal', 'route path')
    # front
    r = c.front_check()
    c.check(r.get('mode') == 'per-session' and r.get('auth') == 'oidc', 'mode/auth')
    c.check(r.get('redirect') == 'https://dtk.io/terminal/oauth2/callback', f"redirect {r.get('redirect')}")
    c.check(sorted(r.get('roles', [])) == ['auditors', 'devops', 'kube-term-app-dev'], f"roles {r.get('roles')}")
    c.check(set(r.get('groups', {}).values()) == set(groups), 'front groups == impersonation list')
    c.check(r.get('namespaces', {}).get('kube-term-app-dev') == ['appdev1 appdev2', 'appdev1'], f"namespaces {r.get('namespaces')}")
    c.check(r.get('namespaces', {}).get('devops') == ['', ''], 'devops namespaces')
    c.check(r.get('apiURL') == 'https://kube-term-api.kube-term.svc:6443', 'api url')
    c.check(r.get('sessionSA') == 'kube-term-session' and r.get('idle') == '30m0s', 'session SA / idle')
    sp = r.get('pod', {})
    if kubernetes_validate and sp:
        try:
            kubernetes_validate.validate(sp, '1.34', strict=True)
            kubernetes_validate.validate(r['secret'], '1.34', strict=True)
        except Exception as e:  # noqa
            c.check(False, f'session pod: {str(e)[:300]}')
    if sp:
        p = pss_restricted(sp['spec'])
        c.check(not p, f'session pod, Pod Security restricted: {p}')
        c.check(sp['spec'].get('nodeSelector') == {'pool': 'terminals'}, 'session nodeSelector')
        c.check(sp['spec']['containers'][0]['resources']['requests'] == {'cpu': '1', 'memory': '256Mi'}, 'session resources')
        c.check(sp['spec'].get('imagePullSecrets') == [{'name': 'regcred'}], 'session pull secrets')
        c.check(sp['spec']['containers'][0]['image'] == c.container('front')['image'], 'session image')
        sl = sp['metadata']['labels']
        c.check(labels_match(snp['spec']['podSelector']['matchLabels'], sl), 'session policy misses session pods')
        c.check(not labels_match(c.deployment()['spec']['selector']['matchLabels'], sl), 'the Deployment would adopt session pods')
        c.check(all(not labels_match(s['spec']['selector'], sl) for s in c.all('Service')), 'a Service selects session pods')
    # admission policies
    if celpy:
        dev, ops = ['kube-term:kube-term-app-dev', 'system:authenticated'], ['kube-term:devops', 'system:authenticated']
        u = 'kube-term:session'
        ns = 'kube-term-appdev-namespaces'
        c.check(vap_allows(c, ns, u, dev, obj=ns_obj('appdev1')) is True, 'app-dev creates appdev1')
        c.check(vap_allows(c, ns, u, dev, obj=ns_obj('appdev3')) is False, 'app-dev creates appdev3')
        c.check(vap_allows(c, ns, u, dev, obj=ns_obj('appdev1', 'privileged')) is False, 'app-dev privileged namespace')
        c.check(vap_allows(c, ns, u, ops, obj=ns_obj('anything')) is None, 'policy applies to devops')
        c.check(vap_allows(c, ns, 'admin', None, obj=ns_obj('anything')) is None, 'policy applies to others')
        rb = 'kube-term-appdev-rolebindings'
        c.check(vap_allows(c, rb, u, dev, namespace='appdev2') is True, 'app-dev binds in appdev2')
        c.check(vap_allows(c, rb, u, dev, namespace='kube-system') is False, 'app-dev binds in kube-system')
    notes, _ = render(c.values, notes=True)
    if HELMR:
        c.check('https://dtk.io/terminal/' in notes and 'kube-term-app-dev: appDev (appdev1, appdev2)' in notes and
                'auditors: external (bind group kube-term:auditors yourself)' in notes, f'notes: {notes}')


def case_basic_session(c):
    users = json.loads(c.get('Secret', 'kube-term-auth')['stringData']['users.json'])
    c.check([(u['username'], u.get('role')) for u in users] == [('sally', 'user-sally'), ('bob', 'user-bob'), ('carol', 'user-carol')], f'users {users}')
    imp = c.get('ClusterRole', 'kube-term-front-impersonate')
    groups = sorted(n for r in imp['rules'] if r['resources'] == ['groups'] for n in r['resourceNames'])
    c.check(groups == ['kube-term:user-bob', 'kube-term:user-carol', 'kube-term:user-sally'], f'groups {groups}')
    c.check(c.subjects('kube-term-devops') == [('Group', 'kube-term:user-bob')], 'devops binding')
    c.check(c.subjects('kube-term-appdev-view') == [('Group', 'kube-term:user-sally')], 'appdev binding')
    c.check(c.get('HTTPRoute') is None, 'route rendered while disabled')
    c.check('OIDC_ISSUER_URL' not in c.env() and c.env()['KUBE_TERM_BASIC_USERS_FILE']['value'] == '/etc/kube-term/auth/users.json', 'basic env')
    vm = [m['name'] for m in c.container('front')['volumeMounts']]
    c.check('auth' in vm, 'users file not mounted')
    r = c.front_check()
    c.check(r.get('users') == [{'username': 'sally', 'role': 'user-sally'}, {'username': 'bob', 'role': 'user-bob'},
                               {'username': 'carol', 'role': 'user-carol'}], f"front users {r.get('users')}")
    c.check(r.get('namespaces', {}).get('user-sally') == ['appdev1 project-x', 'appdev1'], f"namespaces {r.get('namespaces')}")
    if celpy:
        c.check(vap_allows(c, 'kube-term-appdev-namespaces', 'kube-term:session', ['kube-term:user-sally'], obj=ns_obj('project-x')) is True, 'sally creates project-x')
        c.check(vap_allows(c, 'kube-term-appdev-namespaces', 'kube-term:session', ['kube-term:user-sally'], obj=ns_obj('appdev2')) is False, 'sally creates appdev2')
    notes, _ = render(c.values, notes=True)
    if HELMR:
        c.check('port-forward svc/kube-term 8080' in notes, f'notes: {notes}')


def case_oidc_single(c):
    sa = 'system:serviceaccount:kube-term:kube-term'
    c.check(c.container('terminal') is not None, 'no terminal container')
    c.check(c.deployment()['spec']['template']['spec']['serviceAccountName'] == 'kube-term', 'pod SA')
    c.check(c.get('ServiceAccount', 'kube-term')['automountServiceAccountToken'] is True, 'SA token')
    for crb in ['kube-term-appdev-view', 'kube-term-appdev-cluster-read', 'kube-term-appdev-namespaces']:
        c.check(c.subjects(crb) == [('ServiceAccount', 'kube-term')], f'{crb} subjects')
    for kind, name in [('Role', 'kube-term-sessions'), ('ClusterRole', 'kube-term-front-impersonate'), ('ResourceQuota', None),
                       ('NetworkPolicy', None), ('Service', 'kube-term-api')]:
        c.check(c.get(kind, name) is None, f'{kind} {name} in single-pod mode')
    te = c.env('terminal')
    c.check(te['KUBE_TERM_NAMESPACES']['value'] == 'appdev1 project-x' and te['KUBE_TERM_DEFAULT_NAMESPACE']['value'] == 'appdev1', 'terminal namespaces')
    c.check(te['KUBE_TERM_SHARED_ROLE']['value'] == 'appDev', 'shared role')
    c.check(c.env()['OIDC_ALLOWED_GROUPS']['value'] == '/team-a,team-b', 'allowed groups')
    r = c.front_check()
    c.check(r.get('mode') == 'single' and r.get('allowedGroups') == ['team-a', 'team-b'], f'front {r}')
    if celpy:
        c.check(vap_allows(c, 'kube-term-appdev-namespaces', sa, ['system:serviceaccounts'], obj=ns_obj('project-x')) is True, 'SA creates project-x')
        c.check(vap_allows(c, 'kube-term-appdev-namespaces', sa, ['system:serviceaccounts'], obj=ns_obj('other')) is False, 'SA creates other')


def case_read_catalog(c):
    """Single pod: the ServiceAccount is the subject; extra rules; the
    catalog turned off."""
    _, extra = check_read_access(c, [('ServiceAccount', 'kube-term')], catalog=False, extra=True)
    c.check(extra['rules'] == [{'apiGroups': [''], 'resources': ['configmaps'], 'verbs': READ_VERBS},
                               {'apiGroups': ['argoproj.io'], 'resources': ['applications'], 'resourceNames': ['app1'], 'verbs': READ_VERBS}],
            f"extra rules {extra['rules']}")


def case_basic_single_devops(c):
    c.check(c.subjects('kube-term-devops') == [('ServiceAccount', 'kube-term')], 'devops SA binding')
    c.check(not c.all('ValidatingAdmissionPolicy'), 'policies without appDev')
    check_read_access(c, None, catalog=False, extra=False)
    c.check(c.get('ClusterRoleBinding', 'kube-term-appdev-view') is None, 'appDev binding')
    users = json.loads(c.get('Secret')['stringData']['users.json'])
    c.check(all('role' not in u for u in users), 'roles in single-pod users')
    c.check(c.env('terminal')['KUBE_TERM_NAMESPACES']['value'] == '', 'devops namespaces')
    r = c.front_check()
    c.check([u['username'] for u in r.get('users', [])] == ['admin', 'ops'], 'front users')
    notes, _ = render(c.values, notes=True)
    if HELMR:
        c.check('every user who can log in is cluster-admin' in notes, 'devops warning')


def case_oidc_single_external(c):
    c.check(not c.all('ClusterRoleBinding') and not c.all('ValidatingAdmissionPolicy'), 'bindings for external')
    c.front_check()
    notes, _ = render(c.values, notes=True)
    if HELMR:
        c.check('Bind ServiceAccount kube-term/kube-term' in notes, 'external note')


def case_no_policies(c):
    c.check(not c.all('ValidatingAdmissionPolicy'), 'policies rendered')
    c.check(c.get('ClusterRole', 'kube-term-appdev-namespaces') is None, 'namespace rights without policies')
    c.check(c.get('ClusterRoleBinding', 'kube-term-appdev-view') is not None, 'read rights')
    notes, _ = render(c.values, notes=True)
    if HELMR:
        c.check("can't create" in notes, 'no-policies note')


def case_extras(c):
    fe = c.env()
    c.check(c.deployment()['metadata']['name'] == 'foo-kube-term', 'fullname')
    c.check(fe['OIDC_CA_FILE']['value'] == '/etc/kube-term/config/oidc-ca.crt', 'CA file')
    c.check(c.get('ConfigMap')['data']['oidc-ca.crt'].startswith('-----BEGIN CERTIFICATE-----'), 'CA in the ConfigMap')
    c.check(fe['OIDC_CLIENT_SECRET']['valueFrom']['secretKeyRef'] == {'name': 'idp-client', 'key': 'secret'}, 'existing secret')
    c.check(c.get('Secret') is None, 'a Secret with existingSecret')
    c.check(fe['KUBE_TERM_API_URL']['value'] == 'https://foo-kube-term-api.tools.svc:6443', 'api url')
    c.check(fe['EXTRA']['value'] == '1', 'extraEnv')
    c.check(c.container('front')['image'] == 'myrepo/kube-term:v9', 'image')
    c.check(fe['OIDC_REDIRECT_URL']['value'] == 'https://tools.example:8443/kube-term/terminal/oauth2/callback', 'redirect')
    pod = c.deployment()['spec']['template']['spec']
    c.check([v['name'] for v in pod['volumes']][-1] == 'trust', 'extraVolumes')
    c.check(c.container('front')['volumeMounts'][-1]['mountPath'] == '/etc/trust', 'extraVolumeMounts')
    c.check(c.container('sidecar') is not None and pod['initContainers'][0]['name'] == 'init', 'sidecar/init')
    c.check(pod['nodeSelector'] == {'pool': 'system'} and pod['priorityClassName'] == 'high', 'front scheduling')
    rt = c.get('HTTPRoute')['spec']
    c.check(rt['hostnames'] == ['tools.example'] and rt['rules'][0]['matches'][0]['path']['value'] == '/kube-term/terminal', 'route')
    c.check(rt['parentRefs'][0].get('sectionName') is None, 'sectionName')
    imds = c.get('NetworkPolicy', 'foo-kube-term-no-imds')
    c.check(imds and imds['spec']['podSelector']['matchExpressions'][0]['values'] == ['kube-term', 'kube-term-session'], 'imds policy')
    c.check(c.get('ResourceQuota') is None, 'quota disabled')
    co = c.get('ConfigMap')['data']['client-options']
    c.check('fontSize=15' in co and 'macOptionIsMeta=true' in co and 'theme=' not in co, f'client options {co}')
    dels = [r for r in c.all('ClusterRole') if r['metadata'].get('annotations', {}).get('kube-term.io/subject')]
    c.check(all(len(r['metadata']['name']) <= 63 for r in c.docs), 'a name over 63')
    c.check(len({r['metadata']['name'] for r in dels}) == 2, 'per-role names collide')
    r = c.front_check()
    c.check(r.get('basePath') == '/kube-term/terminal', 'front base path')


CASES = [
    ('oidc-session', {
        'externalUrl': 'https://dtk.io', 'httpRoute': ROUTE,
        'auth': {'oidc': {**OIDC, 'clientSecret': 's3cret', 'tls': {'ca': '-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n'},
                          'groups': [{'name': '/kube-term-app-dev', 'role': 'appDev', 'namespaces': ['appdev1', 'appdev2']},
                                     {'name': 'devops', 'role': 'devops', 'namespaces': ['ignored']},
                                     {'name': 'auditors', 'role': 'external'}]}},
        'sessionPod': {'nodeSelector': {'pool': 'terminals'}, 'resources': {'requests': {'cpu': 1, 'memory': '256Mi'}}},
        'imagePullSecrets': [{'name': 'regcred'}]}, case_oidc_session),
    ('basic-session', {
        'httpRoute': {'enabled': False},
        'auth': {'basic': {'enabled': True, 'users': [
            {'username': 'sally', 'password': 'Gw&6Zw#4Mi(7Aq@-', 'role': 'appDev', 'namespaces': ['appdev1', 'project-x']},
            {'username': 'bob', 'password': 12345678, 'role': 'devops'},
            {'username': 'carol', 'password': 'p"w\\', 'role': 'external'}]}}}, case_basic_session),
    ('oidc-single', {
        'mode': 'singlePod', 'externalUrl': 'https://dtk.io', 'httpRoute': ROUTE,
        'auth': {'oidc': {**OIDC, 'groups': [{'name': '/team-a'}, {'name': 'team-b'}],
                          'singlePod': {'role': 'appDev', 'namespaces': ['appdev1', 'project-x']}}}}, case_oidc_single),
    ('basic-single-devops', {
        'mode': 'singlePod', 'httpRoute': {'enabled': False},
        'auth': {'basic': {'enabled': True, 'users': [{'username': 'admin', 'password': 'admin-pw'}, {'username': 'ops', 'password': 'y'}],
                           'singlePod': {'role': 'devops', 'namespaces': ['ignored']}}}}, case_basic_single_devops),
    ('oidc-single-external', {
        'mode': 'singlePod', 'externalUrl': 'https://dtk.io', 'httpRoute': ROUTE,
        'auth': {'oidc': {**OIDC, 'groups': [{'name': 'ops'}], 'singlePod': {'role': 'external'}}}}, case_oidc_single_external),
    ('read-catalog', {
        'mode': 'singlePod', 'externalUrl': 'https://dtk.io', 'httpRoute': ROUTE,
        'auth': {'oidc': {**OIDC, 'groups': [{'name': 'team-a'}], 'singlePod': {'role': 'appDev', 'namespaces': ['appdev1']}}},
        'appDev': {
            'readCatalog': False,
            'extraReadRules': [{'apiGroups': [''], 'resources': ['configmaps']},
                               {'apiGroups': ['argoproj.io'], 'resources': ['applications'], 'resourceNames': ['app1']}]}},
     case_read_catalog),
    ('no-policies', {
        'externalUrl': 'https://dtk.io', 'httpRoute': ROUTE, 'admissionPolicies': {'enabled': False},
        'auth': {'oidc': {**OIDC, 'groups': [{'name': 'dev', 'role': 'appDev', 'namespaces': ['a']}]}}}, case_no_policies),
    ('extras', {
        'externalUrl': 'https://tools.example:8443', 'basePath': '/kube-term/terminal',
        'httpRoute': {'hostname': 'tools.example', 'parentRef': {'name': 'gw', 'namespace': 'gw', 'sectionName': None}},
        'image': {'registry': '', 'repository': 'myrepo/kube-term', 'tag': 'v9'},
        'networkPolicy': {'blockInstanceMetadata': True}, 'perSession': {'quota': {'enabled': False}},
        'auth': {'oidc': {**OIDC, 'existingSecret': 'idp-client', 'existingSecretKey': 'secret', 'tls': {'ca': '-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n'},
                          'groups': [{'name': 'Team_A.very-long-group-name-for-testing', 'role': 'appDev', 'namespaces': ['a']},
                                     {'name': 'team_a.very-long-group-name-for-testing', 'role': 'appDev', 'namespaces': ['b']}]}},
        'front': {'extraEnv': [{'name': 'EXTRA', 'value': '1'}], 'extraVolumes': [{'name': 'trust', 'configMap': {'name': 'trust-bundle'}}],
                  'extraVolumeMounts': [{'name': 'trust', 'mountPath': '/etc/trust'}],
                  'extraContainers': [{'name': 'sidecar', 'image': 'busybox'}], 'initContainers': [{'name': 'init', 'image': 'busybox'}],
                  'nodeSelector': {'pool': 'system'}, 'priorityClassName': 'high'},
        'clientOptions': {'fontSize': 15, 'theme': None, 'extra': {'macOptionIsMeta': True}}}, case_extras, 'foo', 'tools'),
]

S_OIDC = {'externalUrl': 'https://x.io', 'httpRoute': ROUTE, 'auth': {'oidc': {**OIDC, 'groups': [{'name': 'g', 'role': 'devops'}]}}}


def with_(base, patch):
    return merge(copy.deepcopy(base), patch)


# (name, values, where: 'render' or 'schema', expected message fragment[,
# the schema error's JSON path]). helm checks the schema before rendering, so
# a value the chart also checks may be refused by the schema first: a
# 'render' case passes with either message.
ERRORS = [
    ('no auth', {'httpRoute': ROUTE}, 'render', 'enable one of'),
    ('both auth', with_(S_OIDC, {'auth': {'basic': {'enabled': True, 'users': [{'username': 'a', 'password': 'b', 'role': 'devops'}]}}}), 'render', 'not both'),
    ('no issuer', with_(S_OIDC, {'auth': {'oidc': {'issuerUrl': None}}}), 'render', 'issuerUrl is required', '/auth/oidc/issuerUrl'),
    ('no externalUrl', with_(S_OIDC, {'externalUrl': None}), 'render', 'externalUrl is required', '/externalUrl'),
    ('externalUrl path', with_(S_OIDC, {'externalUrl': 'https://x.io/terminal'}), 'render', 'without a path', '/externalUrl'),
    ('no groups', with_(S_OIDC, {'auth': {'oidc': {'groups': []}}}), 'render', 'at least one group', '/auth/oidc/groups'),
    ('group twice', with_(S_OIDC, {'auth': {'oidc': {'groups': [{'name': 'g', 'role': 'devops'}, {'name': '/g', 'role': 'devops'}]}}}), 'render', 'twice'),
    ('group name', with_(S_OIDC, {'auth': {'oidc': {'groups': [{'name': 'team a', 'role': 'devops'}]}}}), 'render', "can't be a role name", '/auth/oidc/groups/0/name'),
    ('oauth2 group', with_(S_OIDC, {'auth': {'oidc': {'groups': [{'name': 'oauth2', 'role': 'devops'}]}}}), 'render', "can't be a role name"),
    ('no role', with_(S_OIDC, {'auth': {'oidc': {'groups': [{'name': 'g'}]}}}), 'render', 'needs role', '/auth/oidc/groups/0'),
    ('appDev no ns', with_(S_OIDC, {'auth': {'oidc': {'groups': [{'name': 'g', 'role': 'appDev'}]}}}), 'render', 'no namespaces'),
    ('ca not PEM', with_(S_OIDC, {'auth': {'oidc': {'tls': {'ca': 'not a certificate'}}}}), 'render', 'must be PEM', '/auth/oidc/tls/ca'),
    ('schema ca not PEM', with_(S_OIDC, {'auth': {'oidc': {'tls': {'ca': 'not a certificate'}}}}), 'schema', 'does not match'),
    ('dropped caPath', with_(S_OIDC, {'auth': {'oidc': {'tls': {'caPath': '/x'}}}}), 'schema', 'Additional properties'),
    ('secret twice', with_(S_OIDC, {'auth': {'oidc': {'clientSecret': 'a', 'existingSecret': 'b'}}}), 'render', 'not both'),
    ('route parent', with_(S_OIDC, {'httpRoute': {'parentRef': {'name': None}}}), 'render', 'parentRef.name'),
    ('bad theme', with_(S_OIDC, {'clientOptions': {'theme': '{bad'}}), 'render', 'not valid JSON'),
    ('title', with_(S_OIDC, {'clientOptions': {'extra': {'titleFixed': 'x'}}}), 'render', 'tab title'),
    ('quota', with_(S_OIDC, {'perSession': {'maxPods': 100}}), 'render', 'at least perSession.maxPods + 2'),
    ('single no role', with_(S_OIDC, {'mode': 'singlePod', 'auth': {'oidc': {'singlePod': {'role': None}}}}), 'render', 'needs auth.oidc.singlePod.role'),
    ('single appDev no ns', with_(S_OIDC, {'mode': 'singlePod'}), 'render', 'needs auth.oidc.singlePod.namespaces'),
    ('basic no users', {'auth': {'basic': {'enabled': True}}, 'httpRoute': {'enabled': False}}, 'render', 'at least one user', '/auth/basic/users'),
    ('basic username', {'auth': {'basic': {'enabled': True, 'users': [{'username': 'Sally', 'password': 'p', 'role': 'devops'}]}}, 'httpRoute': {'enabled': False}}, 'render', 'username'),
    ('basic no password', {'auth': {'basic': {'enabled': True, 'users': [{'username': 'sally', 'password': '', 'role': 'devops'}]}}, 'httpRoute': {'enabled': False}}, 'render', 'no password', '/auth/basic/users/0/password'),
    ('basic twice', {'auth': {'basic': {'enabled': True, 'users': [{'username': 'a', 'password': 'p', 'role': 'devops'}, {'username': 'a', 'password': 'q', 'role': 'devops'}]}}, 'httpRoute': {'enabled': False}}, 'render', 'twice'),
    ('basic no role', {'auth': {'basic': {'enabled': True, 'users': [{'username': 'a', 'password': 'p'}]}}, 'httpRoute': {'enabled': False}}, 'render', 'needs role', '/auth/basic/users/0'),
    ('read: verbs', with_(S_OIDC, {'appDev': {'extraReadRules': [{'apiGroups': ['x.io'], 'resources': ['a'], 'verbs': ['create']}]}}), 'render', 'the chart adds the read verbs', '/appDev/extraReadRules/0'),
    ('read: * group', with_(S_OIDC, {'appDev': {'extraReadRules': [{'apiGroups': ['*'], 'resources': ['a']}]}}), 'render', 'would include the core group', '/appDev/extraReadRules/0/apiGroups/0'),
    ('read: core *', with_(S_OIDC, {'appDev': {'extraReadRules': [{'apiGroups': [''], 'resources': ['*']}]}}), 'render', "isn't allowed: no"),
    ('read: core secrets', with_(S_OIDC, {'appDev': {'extraReadRules': [{'apiGroups': ['', 'x.io'], 'resources': ['secrets']}]}}), 'render', "isn't allowed: no"),
    ('read: pods/exec', with_(S_OIDC, {'appDev': {'extraReadRules': [{'apiGroups': [''], 'resources': ['pods/exec']}]}}), 'render', "isn't allowed: no"),
    ('read: nodes/proxy', with_(S_OIDC, {'appDev': {'extraReadRules': [{'apiGroups': [''], 'resources': ['nodes/proxy']}]}}), 'render', "isn't allowed: no"),
    ('read: catalog not a boolean', with_(S_OIDC, {'appDev': {'readCatalog': {'argo-cd': {'enabled': True}}}}), 'schema', 'is not of type'),
    ('read: no resources', with_(S_OIDC, {'appDev': {'extraReadRules': [{'apiGroups': ['x.io'], 'resources': []}]}}), 'render', 'must both be non-empty', '/appDev/extraReadRules/0/resources'),
    ('read: nonResourceURLs', with_(S_OIDC, {'appDev': {'extraReadRules': [{'nonResourceURLs': ['/metrics'], 'apiGroups': ['x.io'], 'resources': ['a']}]}}), 'schema', 'Additional properties'),
    # schema
    ('unknown key', with_(S_OIDC, {'kubeTermUpstreamPort': 7681}), 'schema', 'Additional properties'),
    ('password not a string', {'auth': {'basic': {'enabled': True, 'users': [{'username': 'a', 'password': True, 'role': 'devops'}]}}, 'httpRoute': {'enabled': False}}, 'schema', 'is not of type'),
    ('dropped none', with_(S_OIDC, {'auth': {'none': {'enabled': True}}}), 'schema', 'Additional properties'),
    ('dropped insecure', with_(S_OIDC, {'auth': {'oidc': {'tls': {'insecure': True}}}}), 'schema', 'Additional properties'),
    ('dropped clusterAdmin', with_(S_OIDC, {'auth': {'oidc': {'clusterAdmin': True}}}), 'schema', 'Additional properties'),
    ('mode', with_(S_OIDC, {'mode': 'single'}), 'schema', 'is not one of'),
    ('role', with_(S_OIDC, {'auth': {'oidc': {'groups': [{'name': 'g', 'role': 'admin'}]}}}), 'schema', 'is not one of'),
    ('duration', with_(S_OIDC, {'idleTimeout': '30 minutes'}), 'schema', 'does not match'),
    ('namespace', with_(S_OIDC, {'auth': {'oidc': {'groups': [{'name': 'g', 'role': 'appDev', 'namespaces': ['Bad_NS']}]}}}), 'schema', 'does not match'),
    ('schema no issuer', with_(S_OIDC, {'auth': {'oidc': {'issuerUrl': None}}}), 'schema', 'issuerUrl'),
    ('schema per-session role', with_(S_OIDC, {'auth': {'oidc': {'groups': [{'name': 'g'}]}}}), 'schema', "'role' is a required property"),
]


def main():
    build_front_test()
    for entry in CASES:
        name, values, fn = entry[:3]
        rel, ns = (entry[3], entry[4]) if len(entry) > 3 else ('kube-term', 'kube-term')
        errs = schema_errors(values)
        if errs:
            FAILURES.append(f'{name}: schema: {errs}')
        docs, err = render(values, rel, ns)
        if err:
            FAILURES.append(f'{name}: render failed: {err}')
            continue
        c = Case(name, docs, values, ns)
        k8s_validate(c)
        pss_check(c)
        fn(c)
        print(f'ok   {name} ({len(docs)} objects)')
    for name, values, where, want, *alt in ERRORS:
        if where == 'schema':
            errs = schema_errors(values)
            ok = any(want in e for e in errs)
            got = errs
        else:
            _, err = render(values)
            ok = err is not None and (want in err or (alt and 'specifications of the schema' in err and f"at '{alt[0]}'" in err))
            got = err
        if not ok:
            FAILURES.append(f'error case {name!r}: want {want!r}, got {got}')
        else:
            print(f'ok   refused: {name}')
    if FAILURES:
        print('\nFAILURES:')
        for f in FAILURES:
            print('  ' + f)
        sys.exit(1)
    print(f'\nall {len(CASES)} cases and {len(ERRORS)} refusals passed')


if __name__ == '__main__':
    main()
