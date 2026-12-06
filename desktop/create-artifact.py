#!/opt/venv/bin/python
"""Create real Office files and standalone HTML slide decks from a JSON outline."""
import argparse, html, json, pathlib, zipfile


def create(kind, spec, output):
    title = str(spec.get('title', 'Untitled'))
    subtitle = str(spec.get('subtitle', ''))
    sections = spec.get('sections', [])
    if not isinstance(sections, list) or not all(isinstance(s, dict) for s in sections):
        raise ValueError('sections must be a list of objects')
    output.parent.mkdir(parents=True, exist_ok=True)
    if kind == 'docx':
        from docx import Document
        from docx.shared import Pt, RGBColor
        doc = Document()
        style = doc.styles['Normal']; style.font.name = 'Calibri'; style.font.size = Pt(11)
        doc.add_heading(title, 0)
        if subtitle: doc.add_paragraph(subtitle, 'Subtitle')
        for section in sections:
            doc.add_heading(str(section.get('title', '')), 1)
            for paragraph in str(section.get('body', '')).split('\n'):
                if paragraph: doc.add_paragraph(paragraph)
            for bullet in section.get('bullets', []): doc.add_paragraph(str(bullet), 'List Bullet')
        doc.save(output)
        Document(output)  # Verify the saved package can be reopened.
    elif kind == 'pptx':
        from pptx import Presentation
        from pptx.util import Inches, Pt
        from pptx.dml.color import RGBColor
        deck = Presentation(); deck.slide_width = Inches(13.333); deck.slide_height = Inches(7.5)
        slides = [{'title':title,'body':subtitle}] + sections
        for number, section in enumerate(slides):
            slide = deck.slides.add_slide(deck.slide_layouts[6])
            slide.background.fill.solid(); slide.background.fill.fore_color.rgb = RGBColor.from_string('111116')
            def textbox(x, y, w, h, text, size, color):
                frame = slide.shapes.add_textbox(Inches(x), Inches(y), Inches(w), Inches(h)).text_frame
                frame.word_wrap = True
                for i, line in enumerate(text.split('\n')):
                    p = frame.paragraphs[0] if i == 0 else frame.add_paragraph()
                    p.text = line; p.font.size = Pt(size); p.font.name = 'Aptos'; p.font.color.rgb = RGBColor.from_string(color)
                return frame
            textbox(.8,.5,11,.4,f'{number+1:02d}  /  {len(slides):02d}',12,'B8A2E3')
            textbox(.8,1.2,11.7,1.5,str(section.get('title','')),36,'F5F5F7')
            content = str(section.get('body',''))
            bullets = section.get('bullets',[])
            if bullets: content += '\n\n' + '\n'.join('• '+str(b) for b in bullets)
            textbox(.8,3,11.7,3.8,content.strip(),22,'D6D6DE')
        deck.save(output)
        Presentation(output)
    else:
        slides = [{'title':title,'body':subtitle}] + sections
        escape=lambda value:html.escape(str(value))
        rendered=[]
        for i, section in enumerate(slides):
            body=escape(section.get('body','')).replace('\n','<br>')
            bullets=''.join('<li>'+escape(b)+'</li>' for b in section.get('bullets',[]))
            rendered.append(f'<section aria-label="Slide {i+1}" class="slide"><small>{i+1:02d} / {len(slides):02d}</small><h1>{escape(section.get("title",""))}</h1><p>{body}</p><ul>{bullets}</ul></section>')
        output.write_text('''<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>'''+escape(title)+'''</title><style>
*{box-sizing:border-box}body{margin:0;background:#111116;color:#f5f5f7;font:24px/1.5 system-ui}.slide{display:none;min-height:100vh;padding:7vh 8vw}.slide.active{display:block}small{color:#b8a2e3}h1{font-size:clamp(32px,5vw,72px);line-height:1.08;max-width:1100px}p,ul{max-width:1000px;color:#d6d6de}nav{position:fixed;bottom:20px;right:30px;display:flex;gap:8px}button{background:#25252c;color:white;border:1px solid #45454e;border-radius:10px;padding:12px 20px;cursor:pointer}@media print{.slide{display:block;page-break-after:always;min-height:95vh}nav{display:none}}</style>'''+''.join(rendered)+'''<nav aria-label="Slides"><button id="prev" aria-label="Previous slide">←</button><button id="next" aria-label="Next slide">→</button></nav><script>
const slides=[...document.querySelectorAll('.slide')];let current=0;function show(n){current=Math.max(0,Math.min(slides.length-1,n));slides.forEach((s,i)=>s.classList.toggle('active',i===current));document.getElementById('prev').disabled=current===0;document.getElementById('next').disabled=current===slides.length-1}document.getElementById('prev').onclick=()=>show(current-1);document.getElementById('next').onclick=()=>show(current+1);addEventListener('keydown',e=>{if(['ArrowRight','PageDown',' '].includes(e.key)){e.preventDefault();show(current+1)}if(['ArrowLeft','PageUp'].includes(e.key)){e.preventDefault();show(current-1)}});show(0);
</script></html>''')
    if output.stat().st_size == 0: raise ValueError('Empty output')
    return output


if __name__ == '__main__':
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('format',choices=['pptx','docx','html']);parser.add_argument('spec',type=pathlib.Path);parser.add_argument('output')
    args=parser.parse_args()
    root=pathlib.Path('/home/agent/workspace/Artifacts').resolve()
    target=(root/args.output).resolve()
    if not target.is_relative_to(root) or target==root: parser.error('Output must be inside workspace/Artifacts')
    if target.suffix.lower()!='.'+args.format: parser.error('Output extension must match format')
    print(create(args.format,json.loads(args.spec.read_text()),target))
