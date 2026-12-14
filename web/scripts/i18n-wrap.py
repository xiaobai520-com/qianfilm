"""
把 .vue 里硬编码的中文文案包成 t('...')，并补 t 的导入。

只处理三类最安全的位置：
  1) 模板里的纯文本节点：<h1>我的项目</h1> -> <h1>{{ t('我的项目') }}</h1>
  2) 模板里的静态可读属性：placeholder="搜索…" -> :placeholder="t('搜索…')"
  3) 模板插值表达式中的单引号中文字面量：{{ a ? '是' : '否' }} -> {{ a ? t('是') : t('否') }}
  4) 脚本里 toast()/confirmDialog()/alertDialog()/promptDialog() 的第一个字符串参数

刻意跳过：模板字符串（含 ${}）、注释、已有 t() 包裹的内容、含 {{ }} 的属性值。
"""
import json
import os
import re
import sys

ZH = re.compile(r'[\u4e00-\u9fff]')
EN = json.load(open('src/i18n/en.json', encoding='utf-8'))


def q(s: str) -> str:
    """生成单引号 JS 字符串字面量"""
    return "'" + s.replace('\\', '\\\\').replace("'", "\\'") + "'"


def wrap_template(tpl: str):
    missed = []

    def text_sub(m):
        raw = m.group(1)
        core = raw.strip()
        if not core or not ZH.search(core) or '{{' in core or '}}' in core:
            return m.group(0)
        if core not in EN:
            missed.append(core)
        lead = raw[: len(raw) - len(raw.lstrip())]
        trail = raw[len(raw.rstrip()):]
        return '>' + lead + '{{ t(' + q(core) + ') }}' + trail + '<'

    tpl = re.sub(r'>([^<>{}]+)<', text_sub, tpl)

    def attr_sub(m):
        space, name, value = m.group(1), m.group(2), m.group(3)
        if not ZH.search(value) or '{' in value or '}' in value:
            return m.group(0)
        if value not in EN:
            missed.append(value)
        return f'{space}:{name}="t({q(value)})"'

    tpl = re.sub(r'(\s)(placeholder|title|aria-label|alt)="([^"]*)"', attr_sub, tpl)

    def expr_sub(m):
        body = m.group(1)
        if not ZH.search(body):
            return m.group(0)

        def lit(mm):
            start = mm.start()
            # 已经是 t('...') 的不再重复包裹
            prefix = body[max(0, start - 2):start]
            if prefix.endswith('t('):
                return mm.group(0)
            value = mm.group(1)
            if value not in EN:
                missed.append(value)
            return 't(' + q(value) + ')'

        # 只处理单引号字面量；反引号（可能含 ${}）跳过
        body = re.sub(r"'([^'\\]*(?:\\.[^'\\]*)*)'", lit, body)
        return '{{' + body + '}}'

    tpl = re.sub(r'\{\{([^{}]+)\}\}', expr_sub, tpl)
    return tpl, missed


SCRIPT_CALL = re.compile(
    r'\b(toast|confirmDialog|alertDialog|promptDialog)\(\s*(\'[^\']*\'|`[^`$]*`)'
)


def wrap_script(script: str):
    missed = []

    def sub(m):
        fn, arg = m.group(1), m.group(2)
        literal = arg[1:-1]
        if not ZH.search(literal) or '${' in literal:
            return m.group(0)
        if literal not in EN:
            missed.append(literal)
        return f'{fn}(t({q(literal)})'

    return SCRIPT_CALL.sub(sub, script), missed


def ensure_import(script: str) -> str:
    if re.search(r"from '@/i18n'", script):
        if re.search(r'import\s*\{[^}]*\bt\b[^}]*\}\s*from\s*\'@/i18n\'', script):
            return script
    # 导入可能是单行，也可能是 `import {\n a, b\n} from '...'` 的多行形式，
    # 取「所有完整导入语句结尾」的最大位置，避免插进花括号里。
    pats = [r'^import[^\n]*\n', r'^\}\s*from\s*\'[^\']*\'[^\n]*\n']
    ends = [m.end() for pat in pats for m in re.finditer(pat, script, re.M)]
    imp = "import { t } from '@/i18n'\n"
    if ends:
        pos = max(ends)
        return script[:pos] + imp + script[pos:]
    return imp + script


def process(path):
    src = open(path, encoding='utf-8').read()
    # 必须贪婪匹配到最后一个 </template>：文件中存在嵌套的 <template v-if>，
    # 非贪婪会第一个内层闭合标签就截断，导致后半段模板漏处理。
    tm = re.search(r'(<template>)(.*)(</template>)', src, re.S)
    if not tm:
        return None
    sm = re.search(r'(<script setup[^>]*>)(.*?)(</script>)', src, re.S)
    if not sm:
        return None

    new_tpl, miss1 = wrap_template(tm.group(2))
    new_script, miss2 = wrap_script(sm.group(2))
    new_script = ensure_import(new_script)

    # script 可能写在 template 之前，必须按绝对位置重排，不能想当然拼接
    spans = sorted([
        (tm.start(2), tm.end(2), new_tpl),
        (sm.start(2), sm.end(2), new_script),
    ])
    parts = []
    pos = 0
    for start, end, rep in spans:
        parts.append(src[pos:start])
        parts.append(rep)
        pos = end
    parts.append(src[pos:])
    out = ''.join(parts)
    open(path, 'w', encoding='utf-8').write(out)
    return miss1 + miss2


if __name__ == '__main__':
    targets = sys.argv[1:]
    all_miss = {}
    for p in targets:
        r = process(p)
        if r is None:
            print('skip', p)
            continue
        if r:
            all_miss[p] = sorted(set(r))
        print('done', p, 'missing:', len(set(r)))
    json.dump(all_miss, open('_i18n_missing.json', 'w', encoding='utf-8'), ensure_ascii=False, indent=1)
    total = sorted({x for v in all_miss.values() for x in v})
    print('缺失词条合计:', len(total))
