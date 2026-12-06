#!/usr/bin/env python3
"""Build the Ankra import from readable manifest sources; contains no credentials."""
import base64, json, pathlib
root=pathlib.Path(__file__).resolve().parents[1]
params=[]
def param(name,title,description,default=None,required=False,pattern=None):
 p={'name':name,'title':title,'description':description,'type':'string','group':'variables','required':required}
 if default is not None:p['default']=default
 if pattern:p['pattern']=pattern
 params.append(p)
param('namespace','Agent namespace','Unique namespace for this agent within its customer playground.',required=True,pattern='^orbit-[a-z0-9-]+$')
param('runtime_image','Desktop runtime image','Published Orbit desktop image pinned by digest. Includes the pinned Hermes source.',required=True,pattern='^.+@sha256:[a-f0-9]{64}$')
param('credentials_secret','Runtime credential Secret','Existing Secret in the agent namespace with ORBIT_RUNTIME_TOKEN and OPENAI_API_KEY. Supply it through SOPS, never plaintext Git.','orbit-runtime')
param('model_base_url','Existing model endpoint','OpenAI-compatible endpoint of the existing scoped Ankra model connection.',required=True)
param('model_id','Model ID','Pinned model identifier supported by the existing connection.',required=True)
param('storage_class','Storage class','Customer playground storage class.','local-path')
param('storage_size','Workspace size','Persistent home directory and Hermes memory.','5Gi')
ns='${{ ankra.namespace }}'
manifest={
 'namespace':{'apiVersion':'v1','kind':'Namespace','metadata':{'name':ns,'labels':{'app.kubernetes.io/part-of':'orbit'}}},
 'workspace':{'apiVersion':'v1','kind':'PersistentVolumeClaim','metadata':{'name':'workspace','namespace':ns},'spec':{'accessModes':['ReadWriteOnce'],'storageClassName':'${{ ankra.storage_class }}','resources':{'requests':{'storage':'${{ ankra.storage_size }}'}}}},
 'computer':{'apiVersion':'apps/v1','kind':'Deployment','metadata':{'name':'computer','namespace':ns},'spec':{'replicas':1,'strategy':{'type':'Recreate'},'selector':{'matchLabels':{'app':'orbit-computer'}},'template':{'metadata':{'labels':{'app':'orbit-computer'}},'spec':{'automountServiceAccountToken':False,'securityContext':{'runAsUser':1000,'runAsGroup':1000,'fsGroup':1000,'seccompProfile':{'type':'RuntimeDefault'}},'containers':[{'name':'computer','image':'${{ ankra.runtime_image }}','ports':[{'containerPort':8081,'name':'http'}],'securityContext':{'allowPrivilegeEscalation':False,'capabilities':{'drop':['ALL']}},'envFrom':[{'secretRef':{'name':'${{ ankra.credentials_secret }}'}}],'env':[{'name':'OPENAI_BASE_URL','value':'${{ ankra.model_base_url }}'},{'name':'LLM_MODEL','value':'${{ ankra.model_id }}'}],'resources':{'requests':{'cpu':'250m','memory':'512Mi'},'limits':{'cpu':'2','memory':'1536Mi'}},'volumeMounts':[{'name':'home','mountPath':'/home/agent'},{'name':'shm','mountPath':'/dev/shm'}],'startupProbe':{'tcpSocket':{'port':8081},'failureThreshold':60,'periodSeconds':2},'readinessProbe':{'tcpSocket':{'port':8081},'periodSeconds':10},'livenessProbe':{'tcpSocket':{'port':8081},'periodSeconds':20}}],'volumes':[{'name':'home','persistentVolumeClaim':{'claimName':'workspace'}},{'name':'shm','emptyDir':{'medium':'Memory','sizeLimit':'256Mi'}}]}}}},
 'service':{'apiVersion':'v1','kind':'Service','metadata':{'name':'computer','namespace':ns},'spec':{'selector':{'app':'orbit-computer'},'ports':[{'name':'http','port':8081,'targetPort':'http'}]}},
 'network':{'apiVersion':'networking.k8s.io/v1','kind':'NetworkPolicy','metadata':{'name':'orbit-computer','namespace':ns},'spec':{'podSelector':{},'policyTypes':['Ingress'],'ingress':[{'from':[{'namespaceSelector':{'matchLabels':{'app.kubernetes.io/part-of':'orbit-control-plane'}}}],'ports':[{'protocol':'TCP','port':8081}]}]}}
}
parents={'namespace':[],'workspace':['namespace'],'computer':['workspace'],'service':['computer'],'network':['namespace']}
records=[]
for name,m in manifest.items():
 text=json.dumps(m,indent=2)+'\n'
 (root/'deploy/manifests'/f'{name}.json').write_text(text)
 records.append({'name':f'orbit-{name}','manifest_base64':base64.b64encode(text.encode()).decode(),'parents':[{'kind':'manifest','name':'orbit-'+p} for p in parents[name]],'encrypted_paths':[]})
doc={'apiVersion':'v1','kind':'ImportCluster','metadata':{'name':'orbit-hermes-computer','description':'Hermes with an Orbit computer: a Go desktop stream and PTY, shared browser and persistent home. Inspired by the Hermes workbench profile; replaces its desktop transport and agent API.','parameters':params},'spec':{'stacks':[{'name':'orbit-hermes-computer','description':'One agent and computer per namespace. Credentials are referenced from an existing SOPS-managed Secret.','addons':[],'manifests':records,'variables':{p['name']:p.get('default','') for p in params}}]}}
(root/'deploy/orbit-hermes-profile.json').write_text(json.dumps(doc,indent=2)+'\n')
