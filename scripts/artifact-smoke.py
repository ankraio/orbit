#!/usr/bin/env python3
"""Run with the runtime's Python, or a venv with python-pptx and python-docx."""
import importlib.util, pathlib, tempfile, zipfile
root=pathlib.Path(__file__).resolve().parents[1]
module=importlib.util.spec_from_file_location('artifacts',root/'desktop/create-artifact.py')
artifacts=importlib.util.module_from_spec(module);module.loader.exec_module(artifacts)
spec={'title':'Quarterly review','subtitle':'October 2026','sections':[{'title':'Progress','body':'Verified results','bullets':['First milestone','<script>unsafe()</script>']}]}
with tempfile.TemporaryDirectory() as tmp:
    for kind in ['pptx','docx','html']:
        out=artifacts.create(kind,spec,pathlib.Path(tmp)/('report.'+kind))
        if kind=='html':
            content=out.read_text()
            assert '&lt;script&gt;unsafe()&lt;/script&gt;' in content
            assert '<script>unsafe()</script>' not in content
            assert content.count('class="slide"')==2
        else:
            with zipfile.ZipFile(out) as package:
                assert package.testzip() is None
                xml='ppt/slides/slide2.xml' if kind=='pptx' else 'word/document.xml'
                assert 'First milestone' in package.read(xml).decode()
        print('PASS',kind,'real output, content and structure')
