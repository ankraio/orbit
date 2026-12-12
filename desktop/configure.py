# Configure the upstream Hermes agent (hermes-agent from PyPI in /opt/venv); Orbit's services are Go.
# Hermes 0.19 treats a "custom" provider pointing at openrouter.ai as no custom endpoint, so an OpenRouter base URL
# is configured as Hermes' own openrouter provider.
import os, pathlib, shutil, urllib.parse, uuid, yaml

home = pathlib.Path(os.environ['HERMES_HOME'])
base_url = os.environ.get('OPENAI_BASE_URL', '')
host = (urllib.parse.urlparse(base_url).hostname or '').lower()
provider = 'openrouter' if host == 'openrouter.ai' or host.endswith('.openrouter.ai') else 'custom'
model = {'default': os.environ.get('LLM_MODEL', ''), 'provider': provider, 'base_url': base_url}
# Hermes sends no key to an endpoint it considers local (a cluster Service included) unless model.api_key is set, and
# Orbit's model server requires one. OpenRouter keys stay in the environment, where Hermes' openrouter provider reads them.
if provider == 'custom' and os.environ.get('OPENAI_API_KEY'):
    model['api_key'] = os.environ['OPENAI_API_KEY']
# A local server can serve a longer context than the model's training metadata reports; Hermes trusts this override.
if os.environ.get('LLM_CONTEXT_LENGTH', '').isdigit():
    model['context_length'] = int(os.environ['LLM_CONTEXT_LENGTH'])
elif os.environ.get('ORBIT_LOCAL_MODEL') == 'true':
    model['context_length'] = 65536

tools = ['terminal', 'file', 'skills', 'cronjob', 'orbit_browser']
config = {
    'model': model,
    'terminal': {'backend': 'local', 'cwd': '/home/agent/workspace'},
    'agent': {'max_turns': 30, 'reasoning_effort': 'none'},
    # orbit_browser is a user plugin copied below; Hermes loads user plugins only when they are listed here.
    'plugins': {'enabled': ['orbit_browser']},
    'platform_toolsets': {
        'api_server': tools,
        # Scheduled monitors use read-only CLI/HTTP checks, never the visible desktop or browser.
        'cron': ['terminal', 'file'],
    },
    # A plugin toolset Hermes has not "seen" for a platform is enabled there by default; marking it known keeps the
    # browser out of cron runs.
    'known_plugin_toolsets': {'cron': ['orbit_browser']},
}
# OpenCode Go refuses a chat that carries no x-opencode-session header, and Hermes sends headers only from a provider
# entry with the model's base URL. The session is this computer: the ID lives in its persistent home.
endpoint = urllib.parse.urlparse(base_url)
if (endpoint.hostname or '').lower() == 'opencode.ai' and 'go' in endpoint.path.split('/'):
    session = home / 'orbit-opencode-session'
    if not session.exists():
        session.write_text(f'orbit-{uuid.uuid4()}')
    config['custom_providers'] = [
        {'name': 'opencode-go', 'base_url': base_url, 'extra_headers': {'x-opencode-session': session.read_text()}},
    ]
if os.environ.get('ORBIT_LOCAL_MODEL') == 'true':
    config['compression'] = {'enabled': True, 'threshold': 0.85}
path = home / 'config.yaml'
path.write_text(yaml.safe_dump(config))
path.chmod(0o600)

# SOUL.md is Hermes' identity slot. Its default says the agent is "Hermes Agent, created by Nous Research", which is
# what the agent answered when asked which model it is. Orbit owns this file and rewrites it on every start.
model_name = os.environ.get('LLM_MODEL', '')
(home / 'SOUL.md').write_text(
    'You are an Orbit agent by Ankra, with your own computer. Your name and mission come from Orbit\'s instructions in '
    'each conversation. You run on the Hermes agent runtime (open source, by Nous Research)'
    + (f', and the language model behind you is {model_name}.' if model_name else '.')
    + ' You are helpful and direct: you do what is asked with your tools, check the result, and report briefly what you '
    'did and what you found.\n'
)

# Refresh Orbit's packaged plugin and skills in this agent's persistent home without touching the user's own.
shutil.copytree('/opt/orbit/hermes-plugins/orbit_browser', home / 'plugins' / 'orbit_browser', dirs_exist_ok=True)
for source in pathlib.Path('/opt/orbit/skills').iterdir():
    if source.is_dir():
        for destination in [home / 'skills', pathlib.Path.home() / '.codex/skills', pathlib.Path.home() / '.claude/skills']:
            shutil.copytree(source, destination / source.name, dirs_exist_ok=True)

workspace = pathlib.Path.home() / 'workspace'
instructions = workspace / 'AGENTS.md'
default_instructions = (
    'Read /opt/orbit/skills/orbit-workspace/SKILL.md for this computer\'s tools and workflows.\n'
    'Use Ankra CLI for Kubernetes; read /opt/orbit/skills/ankra-platform-principles/SKILL.md first.\n'
    'Work in the organisation the user is signed in to with `ankra login`, on its playground cluster unless they name '
    'another.\n'
)
# Orbit's earlier default pinned one organisation and cluster; replace it, but never a file the user has edited.
earlier_default = (
    'Read /opt/orbit/skills/orbit-workspace/SKILL.md for this computer\'s tools and workflows.\n'
    'Use Ankra CLI for Kubernetes; read /opt/orbit/skills/ankra-platform-principles/SKILL.md first.\n'
    'Use ANKRA_ORG and ORBIT_ANKRA_CLUSTER for this customer, never another customer.\n'
)
if not instructions.exists() or instructions.read_text() == earlier_default:
    instructions.write_text(default_instructions)
claude_instructions = workspace / 'CLAUDE.md'
if not claude_instructions.exists():
    claude_instructions.write_text('@AGENTS.md\n')
