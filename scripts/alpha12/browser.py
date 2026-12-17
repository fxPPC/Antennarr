"""Run the production server on disposable loopback listeners for the browser suite."""
import importlib.util
from pathlib import Path
import subprocess
import tempfile
from urllib.error import HTTPError

SCRIPTS = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('compat', SCRIPTS / 'test-patch-compatibility.py')
compat = importlib.util.module_from_spec(spec)
spec.loader.exec_module(compat)

with tempfile.TemporaryDirectory(prefix='antennarr-alpha-ui-') as tmp:
    root = Path(tmp)
    binary = root / 'antennarr'
    subprocess.run(['go', 'build', '-o', binary, './cmd/antennarr'], cwd=SCRIPTS.parent, check=True)
    app = compat.Installation(root / 'data')
    with app.running(binary):
        subprocess.run(['node', str(SCRIPTS / 'test-alpha-ui.mjs'), '--server', app.admin], check=True)

    # Check the browser's saved choices after restart. The following API
    # checks then have their own request allowance on the loopback client.
    with app.running(binary):
        compat.check(app.request('/api/setup')['state'], 'dismissed', 'skipped wizard stays closed')
        compat.check(app.request('/api/settings')['xmltv_disabled'], False, 'XMLTV still enabled after restart')
        try:
            app.request('/api/network', {'port_range': '49192-49198'})
        except HTTPError as exc:
            compat.check(exc.code, 409, 'deployment-managed ports')
        else:
            raise AssertionError('Accepted editing deployment-managed ports')

        profile = app.request('/api/profiles')[0]
        saved_url = 'http://localhost:' + app.tuner.rsplit(':', 1)[1]
        pending = app.request('/api/network', {'tuner_url': saved_url})
        compat.check((pending['pending'], pending['active_url']), (True, app.tuner), 'staged override')
        app.request('/api/settings', {'xmltv_disabled': True})
        app.request('/api/settings', {'roster_target': 12})

    localhost = app.tuner
    app.tuner = saved_url
    with app.running(binary):
        compat.check(app.request('/api/network')['pending'], False, 'restart applied network settings')
        current = app.request('/api/profiles')[0]
        compat.check(current['tuner_url'], saved_url, 'advertised client URL after restart')
        compat.check(current['device_id'], profile['device_id'], 'tuner device identity')
        compat.check(app.request('/api/settings')['roster_target'], 12, 'settings save preserved')
        compat.check(app.request('/api/settings')['xmltv_disabled'], True, 'guide setting persisted')
        compat.check(current['xmltv_disabled'], True, 'global guide switch after restart')
        app.request('/api/network', {'tuner_url': ''})
    app.tuner = localhost
    with app.running(binary):
        compat.check(app.request('/api/network')['active_url'], localhost, 'reset to deployment URL')
    print('PASS network settings persist through restart and preserve tuner identity')
