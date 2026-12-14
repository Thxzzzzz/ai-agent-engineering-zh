# 用法：python3 scripts/sync-code.py . <页面...>
# 页面里 <pre data-title="相对路径"> 的代码块，若参考实现里有该文件，就换成它的当前内容（转义后）。
# lang-go 的块对应 agent-lab-go/，其余对应 agent-lab/；两边同名的数据文件（yaml/json 等）在 Go 版块上写 data-lab="go"。
import html, os, re, sys
root, pages = sys.argv[1], sys.argv[2:]
labs = {'go': os.path.join(root, 'agent-lab-go')}
default_lab = os.path.join(root, 'agent-lab')
pat = re.compile(r'(<pre data-title="([^"]+)"><code class="lang-(\w+)"(?: data-lab="(\w+)")?>\n)(.*?)(\n</code></pre>)', re.S)
for page in pages:
    path = os.path.join(root, page)
    s = open(path, encoding='utf-8').read()
    changed, kept, missing = [], 0, []
    def rep(m):
        global kept
        title = m.group(2)
        f = os.path.join(labs.get(m.group(4) or m.group(3), default_lab), title)
        if not os.path.isfile(f):
            if '/' in title or title.endswith(('.ts', '.go', '.json', '.md', '.jsonl')):
                missing.append(title)
            return m.group(0)
        new = html.escape(open(f, encoding='utf-8').read().strip('\n'), quote=False)
        if new == m.group(5):
            return m.group(0)
        changed.append(title)
        return m.group(1) + new + m.group(6)
    s2 = pat.sub(rep, s)
    open(path, 'w', encoding='utf-8').write(s2)
    print(f'{page}: 更新 {len(changed)} {changed}  无对应文件 {missing}')
