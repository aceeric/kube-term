#!/usr/bin/env python3
"""Reflow markdown paragraphs and list items to a width, and turn inline
links into reference links defined at the bottom of the page.

Leaves alone: fenced code, tables, headings, link definitions, HTML lines,
helm template lines ({{ ... }}), and blank lines.
"""
import re
import sys

WIDTH = 82

FENCE = re.compile(r'^\s*(```|~~~)')
ITEM = re.compile(r'^(\s*)([-*+]|\d+[.)])(\s+)')
DEF = re.compile(r'^\s{0,3}\[([^\]]+)\]:\s*(\S+)')
# a token that would start a block construct if it began a line
DANGER = re.compile(r'^([-*+]|\d+[.)]|#+|>|\||=+|-{2,})$')


def tokens(text):
    """Split on spaces, keeping `code`, [link text][ref] and (...) after ]
    together."""
    out, i, n = [], 0, len(text)
    cur = ''
    depth_sq = 0
    in_code = None
    while i < n:
        c = text[i]
        if in_code:
            if text.startswith(in_code, i):
                cur += in_code
                i += len(in_code)
                in_code = None
                continue
            cur += c
            i += 1
            continue
        if c == '`':
            m = re.match(r'`+', text[i:])
            in_code = m.group(0)
            cur += in_code
            i += len(in_code)
            continue
        if c == '[':
            depth_sq += 1
        elif c == ']' and depth_sq:
            depth_sq -= 1
        if c == ' ' and not depth_sq:
            if cur:
                out.append(cur)
            cur = ''
        else:
            cur += c
        i += 1
    if cur:
        out.append(cur)
    # glue dangerous tokens to the one before
    glued = []
    for t in out:
        if glued and DANGER.match(t):
            glued[-1] += ' ' + t
        else:
            glued.append(t)
    return glued


def fill(words, first, rest):
    lines, line = [], first
    empty = True
    for w in words:
        if empty:
            line += w
            empty = False
        elif len(line) + 1 + len(w) <= WIDTH:
            line += ' ' + w
        else:
            lines.append(line)
            line = rest + w
    lines.append(line)
    return lines


def wrappable(line):
    s = line.strip()
    if not s:
        return False
    if s.startswith(('#', '|', '<', '{{')) or DEF.match(line):
        return False
    if re.match(r'^(-{3,}|\*{3,}|_{3,})$', s):
        return False
    return True


def reflow(text):
    lines = text.split('\n')
    out, i, n = [], 0, len(lines)
    in_fence = None
    while i < n:
        line = lines[i]
        m = FENCE.match(line)
        if in_fence:
            out.append(line)
            if m and m.group(1) == in_fence:
                in_fence = None
            i += 1
            continue
        if m:
            in_fence = m.group(1)
            out.append(line)
            i += 1
            continue
        if not wrappable(line):
            out.append(line)
            i += 1
            continue
        bq = re.match(r'^(\s*>\s?)', line)
        if bq:
            pre = bq.group(1).rstrip() + ' '
            body = []
            while i < n and re.match(r'^\s*>', lines[i]):
                body.append(re.sub(r'^\s*>\s?', '', lines[i]).strip())
                i += 1
            if all(body):
                out.extend(fill(tokens(' '.join(body)), pre, pre))
            else:
                out.extend(pre.rstrip() + (' ' + b if b else '') for b in body)
            continue
        # a block: this line plus continuation lines (not a new item, not
        # unwrappable, not a fence)
        im = ITEM.match(line)
        if im:
            first = im.group(1) + im.group(2) + ' '
            rest = ' ' * len(first)
            body = [line[im.end():]]
        else:
            ind = re.match(r'^\s*', line).group(0)
            first = rest = ind
            body = [line.strip()]
        i += 1
        while i < n and wrappable(lines[i]) and not ITEM.match(lines[i]) \
                and not FENCE.match(lines[i]) \
                and not re.match(r'^\s*>', lines[i]):
            body.append(lines[i].strip())
            i += 1
        out.extend(fill(tokens(' '.join(body)), first, rest))
    return '\n'.join(out)


INLINE = re.compile(r'(!?)\[((?:[^\[\]]|\[[^\[\]]*\])+)\]\(([^)\s]+)\)')


def relink(text):
    lines = text.split('\n')
    defs = {}
    order = []
    for line in lines:
        m = DEF.match(line)
        if m:
            defs[m.group(1).lower()] = m.group(2)
    new = []

    def label_for(txt, url):
        key = txt.lower()
        if key in defs:
            if defs[key] == url:
                return None
            k = 2
            while f'{key}-{k}' in defs and defs[f'{key}-{k}'] != url:
                k += 1
            lab = f'{txt}-{k}'
            if lab.lower() not in defs:
                defs[lab.lower()] = url
                order.append((lab, url))
            return lab
        defs[key] = url
        order.append((txt, url))
        return None

    in_fence = None
    for line in lines:
        m = FENCE.match(line)
        if in_fence:
            new.append(line)
            if m and m.group(1) == in_fence:
                in_fence = None
            continue
        if m:
            in_fence = m.group(1)
            new.append(line)
            continue
        # don't touch inside code spans
        parts = re.split(r'(`+[^`]*`+)', line)
        for j in range(0, len(parts), 2):
            def sub(mm):
                bang, txt, url = mm.groups()
                if '[' in txt:          # nested (badge): leave for a human
                    return mm.group(0)
                lab = label_for(txt, url)
                return f'{bang}[{txt}]' + (f'[{lab}]' if lab else '')
            parts[j] = INLINE.sub(sub, parts[j])
        new.append(''.join(parts))
    text = '\n'.join(new)
    if order:
        text = text.rstrip('\n') + '\n'
        last = text.rstrip('\n').split('\n')[-1]
        if not DEF.match(last):
            text += '\n'
        text += ''.join(f'[{lab}]: {url}\n' for lab, url in order)
    return text


if __name__ == '__main__':
    for f in sys.argv[1:]:
        s = open(f).read()
        s = relink(s)
        s = reflow(s)
        if not s.endswith('\n'):
            s += '\n'
        open(f, 'w').write(s)
