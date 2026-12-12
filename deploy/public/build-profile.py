#!/usr/bin/env python3
"""Compile deploy/public into deploy/public/profile.yaml, the public Orbit stack profile.

The profile is the architecture the Deploy on Ankra button installs. Publish it with
`ankra stack-profiles import deploy/public/profile.yaml --as-draft` after the stack it describes has run on a cluster.
The file holds no credentials: the two secrets are profile parameters the person deploying supplies.
"""
import base64
import pathlib

import yaml

root = pathlib.Path(__file__).resolve().parent
deploy_file = yaml.safe_load((root.parent.parent / '.ankra' / 'deploy.yaml').read_text())
stack = deploy_file['spec']['stack']

secret_keys = ['OPENAI_API_KEY', 'ORBIT_ADMIN_PASSWORD']
profile_secret = {
    'apiVersion': 'v1',
    'kind': 'Secret',
    'metadata': {'name': 'orbit-env', 'namespace': 'orbit'},
    'type': 'Opaque',
    'stringData': {key: '' for key in secret_keys},
}


def manifest_text(entry):
    if entry['name'] == 'secret-orbit-env':
        return yaml.safe_dump(profile_secret, sort_keys=False)
    return (root.parent.parent / entry['from_file']).read_text()


def parameter(name, title, description, *, kind='string', group='variables', default=None, required=False,
              enum_values=None, options=None, path=None, resource_name=None):
    record = {
        'name': name, 'title': title, 'description': description, 'type': kind, 'group': group,
        'default': default, 'required': required, 'enum_values': enum_values or [], 'pattern': None,
        'path': path, 'resource_kind': 'manifest' if resource_name else None, 'resource_name': resource_name,
    }
    if options:
        record['options'] = options
    return record


models = [
    ('claude-haiku', 'Claude Haiku 5.5 on OpenRouter', 'https://openrouter.ai/api/v1', 'anthropic/claude-haiku-5.5', '200000'),
    ('gemini-flash', 'Gemini 2.5 Flash on OpenRouter', 'https://openrouter.ai/api/v1', 'google/gemini-2.5-flash', '1048576'),
]
parameters = [
    parameter(
        'MODEL_PRESET', 'Model',
        'The model every agent uses, through an OpenAI-compatible endpoint. Custom keeps the endpoint, model and '
        'context length below.',
        kind='enum', default='claude-haiku', enum_values=[value for value, *_ in models] + ['custom'],
        options=[
            {'value': value, 'title': title,
             'sets': {'MODEL_BASE_URL': url, 'LLM_MODEL': model, 'MODEL_CONTEXT_LENGTH': context}}
            for value, title, url, model, context in models
        ] + [{'value': 'custom', 'title': 'Another OpenAI-compatible endpoint', 'sets': {}}],
    ),
    parameter('MODEL_BASE_URL', 'Model endpoint', 'OpenAI-compatible base URL. The Model choice sets it.',
              default='https://openrouter.ai/api/v1'),
    parameter('LLM_MODEL', 'Model ID', 'Model name at that endpoint. The Model choice sets it.',
              default='anthropic/claude-haiku-5.5'),
    parameter('MODEL_CONTEXT_LENGTH', 'Context length', "The model's real context window in tokens. Hermes sizes tool "
              'results from it, so a smaller value cuts long web pages short.', default='200000'),
    parameter('SIGNUP', 'Open sign-up', 'on lets anyone with the address create an account and run a computer. '
              'Every computer can read the model key, so keep it off unless that key has a spending limit.',
              kind='enum', default='off', enum_values=['off', 'on']),
    parameter('manifest.secret-orbit-env.OPENAI_API_KEY', 'Model API key',
              'Key issued by the model endpoint above: an OpenRouter key unless you chose another endpoint. Every agent '
              'computer can read it: use a key with a spending limit.',
              kind='secret', group='secrets', required=True, path='OPENAI_API_KEY', resource_name='secret-orbit-env'),
    parameter('manifest.secret-orbit-env.ORBIT_ADMIN_PASSWORD', 'Administrator password',
              'At least 16 characters. Sign in to Orbit with an empty username and this password.',
              kind='secret', group='secrets', required=True, path='ORBIT_ADMIN_PASSWORD',
              resource_name='secret-orbit-env'),
]

variables = dict(stack['variables'])
for record in parameters:
    if record['group'] == 'variables' and record['default'] is not None and record['name'] != 'MODEL_PRESET':
        variables[record['name']] = record['default']

manifests = []
for entry in stack['manifests']:
    manifests.append({
        'name': entry['name'],
        'manifest_base64': base64.b64encode(manifest_text(entry).encode()).decode(),
        'parents': [{'name': parent['name'], 'kind': parent['kind']} for parent in entry.get('parents', [])],
        'encrypted_paths': secret_keys if entry['name'] == 'secret-orbit-env' else [],
    })

profile = {
    'apiVersion': 'v1',
    'kind': 'ImportCluster',
    'metadata': {
        'name': 'orbit',
        'description': deploy_file['metadata']['description'],
        'parameters': parameters,
    },
    'spec': {
        'stacks': [{
            'name': 'orbit',
            'description': stack['description'],
            'variables': variables,
            'manifests': manifests,
            'addons': [],
            'applications': [],
        }],
    },
}

header = ('# Generated by deploy/public/build-profile.py from .ankra/deploy.yaml and deploy/public/manifests.\n'
          '# Do not edit by hand: change the sources and run the script again.\n')
(root / 'profile.yaml').write_text(header + yaml.safe_dump(profile, sort_keys=False, width=120))
print(f"wrote {root / 'profile.yaml'}: {len(manifests)} manifests, {len(parameters)} parameters")
