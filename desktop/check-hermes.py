"""Build-time check that this Hermes release still honours the configuration Orbit relies on.

configure.py writes a scratch Hermes home exactly as a computer would at startup; this resolves it through the same
functions Hermes' API server uses and fails the image build if the orbit_browser plugin tool is not offered to chats,
reaches cron runs, optional reasoning is not switched off, the agent identity is not Orbit's, or an OpenCode Go chat
would go out without its session header.
"""
import os
import pathlib
import subprocess
import sys
import tempfile

scratch = pathlib.Path(tempfile.mkdtemp(prefix='orbit-hermes-check-'))
home = scratch / 'home'
(home / 'workspace').mkdir(parents=True)
(home / '.hermes').mkdir()
os.environ.update({
    'HOME': str(home), 'HERMES_HOME': str(home / '.hermes'), 'OPENAI_BASE_URL': 'http://model.invalid/v1',
    'OPENAI_API_KEY': 'build-check-key', 'LLM_MODEL': 'build-check-model', 'LLM_CONTEXT_LENGTH': '65536',
})
subprocess.run([sys.executable, '/opt/orbit/configure.py'], check=True)

from gateway.run import GatewayRunner, _load_gateway_config  # noqa: E402  (HERMES_HOME must be set first)
from hermes_cli.tools_config import _get_platform_tools  # noqa: E402
from model_tools import get_tool_definitions  # noqa: E402
from tools.registry import registry  # noqa: E402
from agent.prompt_builder import load_soul_md  # noqa: E402

config = _load_gateway_config()
failures = []
api_server_toolsets = sorted(_get_platform_tools(config, 'api_server'))
if 'orbit_browser' not in api_server_toolsets:
    failures.append(f'orbit_browser is not an api_server toolset: {api_server_toolsets}')
if registry.get_entry('orbit_browser') is None:
    failures.append('the orbit_browser plugin did not register its tool')
if registry.get_entry('orbit_research') is None:
    failures.append('the orbit_browser plugin did not register orbit_research')
if registry.get_entry('orbit_handoff') is None:
    failures.append('the orbit_browser plugin did not register orbit_handoff')
offered = {definition['function']['name'] for definition in get_tool_definitions(enabled_toolsets=api_server_toolsets, quiet_mode=True)}
for tool in ('orbit_browser', 'terminal'):
    if tool not in offered:
        failures.append(f'{tool} is not offered to API server chats: {sorted(offered)}')
cron_toolsets = sorted(_get_platform_tools(config, 'cron'))
if 'orbit_browser' in cron_toolsets:
    failures.append(f'cron runs would get the browser: {cron_toolsets}')
reasoning = GatewayRunner._load_reasoning_config()
if reasoning != {'enabled': False}:
    failures.append(f'optional reasoning is not disabled: {reasoning}')
soul = load_soul_md() or ''
if 'Orbit agent' not in soul or 'build-check-model' not in soul:
    failures.append('SOUL.md (the agent identity) is not Orbit\'s')
# A second scratch computer on OpenCode Go, read by a fresh interpreter because Hermes caches its home.
go_home = scratch / 'go-home'
(go_home / 'workspace').mkdir(parents=True)
(go_home / '.hermes').mkdir()
go_environment = {**os.environ, 'HOME': str(go_home), 'HERMES_HOME': str(go_home / '.hermes'),
                  'OPENAI_BASE_URL': 'https://opencode.ai/zen/go/v1'}
subprocess.run([sys.executable, '/opt/orbit/configure.py'], check=True, env=go_environment)
go_headers = subprocess.run(
    [sys.executable, '-c', 'from hermes_cli.config import get_custom_provider_extra_headers as headers, load_config; '
     'print(sorted(headers("https://opencode.ai/zen/go/v1", config=load_config())))'],
    check=True, env=go_environment, capture_output=True, text=True).stdout.strip()
if go_headers != "['x-opencode-session']":
    failures.append(f'an OpenCode Go chat would not carry x-opencode-session: {go_headers}')
if failures:
    sys.exit('Hermes no longer matches Orbit\'s configuration:\n- ' + '\n- '.join(failures))
print('Hermes configuration check passed:', ', '.join(api_server_toolsets))
