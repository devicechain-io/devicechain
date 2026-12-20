# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Find tagged source deprecations and verify reviewed upgrade-note evidence.

The source readers recognize direct declarations and simple wiring. Complex exports,
command factories and SDK signatures use the same reviewed evidence as wire removals.
"""

import json
from pathlib import Path, PurePosixPath
import posixpath
import re
import subprocess
import sys
import tarfile


NOTES = 'docs/docs/deployment/releases-and-upgrades.md'
EVIDENCE = Path('hack/deprecation-evidence.tsv')
SDK = 'sdks/csharp/src/DeviceChain.Sdk/'
CLI = 'backend/cli/cmd/'
VERSION = r'v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)'
IDENTIFIER = r'[A-Za-z_$][\w$]*'


def release_files(tag, paths):
    """Read all requested paths at this tag in a single archive stream."""
    # A source directory may not exist yet. Distinguish that from an unreadable tree.
    found = subprocess.check_output(
        ['git', 'ls-tree', '--name-only', tag, '--', *sorted(paths)], text=True).splitlines()
    if not found:
        return {}
    with subprocess.Popen(['git', '-c', 'core.autocrlf=false', 'archive', '--format=tar', tag, '--', *found],
                          stdout=subprocess.PIPE) as git:
        try:
            with tarfile.open(fileobj=git.stdout, mode='r|') as archive:
                files = {file.name: archive.extractfile(file).read().decode('utf-8-sig', errors='surrogateescape')
                         for file in archive if file.isfile() and (
                             file.name.endswith(('.ts', '.tsx', '.go', '.cs', '/package.json',
                                                 '/PublicAPI.Shipped.txt', '/PublicAPI.Unshipped.txt'))
                             or file.name == NOTES)}
        except (tarfile.TarError, UnicodeError) as error:
            raise ValueError(f'cannot read deprecation files of {tag}: {error}') from error
        if git.wait():
            raise ValueError(f'cannot read deprecation files of {tag}')
    return files


def npm_deprecated(files, package, coordinate, kind):
    subpath, _, name = coordinate.partition(':')
    if kind != 'export-removed' or not re.fullmatch(IDENTIFIER, name):
        return False
    folder = f'frontend/packages/{package.removeprefix("@devicechain/")}'
    manifest = json.loads(files.get(f'{folder}/package.json', '{}'))
    target = manifest.get('exports', {}).get(subpath)
    if manifest.get('name') != package or not isinstance(target, dict):
        return False
    types = target.get('types', '')
    if not types.startswith('./dist/') or not types.endswith('.d.ts'):
        return False

    def marked(path, symbol, seen):
        if (path, symbol) in seen:
            return False
        seen.add((path, symbol))
        paths = [p for p in (path + '.ts', path + '.tsx', path + '/index.ts', path + '/index.tsx') if p in files]
        if len(paths) != 1:
            return False
        source = files[paths[0]]
        # Keep JSDoc tokens and quoted strings intact while recognizing direct exports,
        # marked specifiers and explicit relative re-exports.
        doc = r'/\*\*(?:(?!\*/)[\s\S])*?@deprecated\b(?:(?!\*/)[\s\S])*?\*/'
        quoted_symbol = re.escape(symbol)
        if re.search(rf'(?m)^[ \t]*{doc}\s*export\s+(?:declare\s+)?(?:async\s+)?'
                     rf'(?:const|let|function|interface|type|class|enum)\s+{quoted_symbol}(?![\w$])', source):
            return True
        for block in re.finditer(r'''(?ms)^export\s+(?:type\s+)?\{([^{}]*)\}\s*from\s*['"]([^'"\n]+)['"]''', source):
            specifiers, module = block.groups()
            # Split on commas outside comments, including commas in deprecation messages.
            for specifier in re.finditer(rf'(?:^|,)\s*({doc})?\s*(?:type\s+)?({IDENTIFIER})'
                                         rf'(?:\s+as\s+({IDENTIFIER}))?\s*(?=,|$)', specifiers):
                marker, original, alias = specifier.groups()
                if (alias or original) == symbol:
                    return bool(marker) or (module.startswith('.') and marked(
                        posixpath.normpath(posixpath.join(posixpath.dirname(paths[0]), module)), original, seen))
        return False

    return marked(f'{folder}/src/{types[len("./dist/"):-len(".d.ts")]}', name, set())


def dcctl_deprecated(files, _scope, coordinate, kind):
    command, _, flag = coordinate.partition(':--')
    source = '\n'.join(text for path, text in files.items() if path.startswith(CLI) and not path.endswith('_test.go'))
    # Strip comments and raw string bodies, retaining interpreted strings for Cobra names.
    source = re.sub(r'"(?:\\.|[^"\\\n])*"|`[^`]*`|/\*[\s\S]*?\*/|//[^\n]*',
                    lambda token: token[0] if token[0].startswith('"') else ' ', source)
    commands = {}
    for m in re.finditer(r'(?m)^var\s+(\w+)\s*=\s*&cobra\.Command\s*\{(.*?)^\}', source, re.S):
        use = re.search(r'(?m)^\s*Use:\s*"([\w-]+)[ "]', m[2])
        if use:
            commands[m[1]] = (use[1], m[2])
    parent = 'rootCmd'
    for part in command.split('.'):
        children = re.findall(rf'\b{re.escape(parent)}\.AddCommand\(([^()]+)\)', source)
        matches = {child.strip() for call in children for child in call.split(',')
                   if commands.get(child.strip(), (None,))[0] == part}
        if len(matches) != 1:
            return False
        parent, = matches
    receiver = re.escape(parent)
    if kind == 'command-removed':
        return bool(re.search(r'(?m)^\s*Deprecated:\s*"[^"\n]+"', commands[parent][1]) or
                    re.search(rf'(?m)^\s*{receiver}\.Deprecated\s*=\s*"[^"\n]+"', source))
    if kind == 'flag-removed' and flag:
        name = re.escape(flag)
        direct = rf'{receiver}\.(?:Persistent)?Flags\(\)\.MarkDeprecated\(\s*"{name}"'
        helper = rf'markDeprecatedVisible\(\s*{receiver}\s*,\s*"{name}"'
        marker = re.search(rf'\b(?:{direct}|{helper})\s*,\s*("[^"\n]+"|\w+)\s*\)', source)
        if marker:
            message = marker[1]
            return message.startswith('"') or bool(re.search(rf'(?m)^const {message}\s*=\s*"[^"\n]+"', source))
    return False


def csharp_deprecated(files, _scope, coordinate, _kind):
    # PublicAPI signatures can contain spaces. Require the released full signature and
    # an unambiguous declaration in a top-level type. Overloads need reviewed evidence.
    api = '\n'.join(files.get(f'{SDK}PublicAPI.{status}.txt', '') for status in ('Shipped', 'Unshipped'))
    if coordinate not in api.splitlines():
        return False
    symbol = re.sub(r'^(?:static|virtual|override|abstract|sealed) ', '', coordinate.split(' -> ', 1)[0])
    member = re.fullmatch(r'([\w.]+)\.(\w+)(?:\([^()]*\)|\.(?:get|set|init))?', symbol)
    if not member or '.' not in member[1]:
        return False
    namespace, owner = member[1].rsplit('.', 1)
    matches = []
    for path, source in files.items():
        if not path.endswith('.cs') or not re.search(rf'^namespace\s+{re.escape(namespace)}\s*;', source, re.M):
            continue
        # Match members at the indentation used for direct declarations in this SDK.
        m = re.search(rf'(?ms)^public [^{{\n]*\b(?:class|struct|record)\s+{re.escape(owner)}\b[^{{;]*\{{(.*?)^\}}', source)
        if m:
            matches.extend(re.findall(rf'(?m)((?:^    \[[^\n]+\]\n)*)^    public [^\n(;{{=]*\b'
                                      rf'{member[2]}\s*(?=\(|\{{|=>|$)', m[1]))
    return len(matches) == 1 and bool(re.search(r'(?m)^    \[(?:System\.)?Obsolete(?:Attribute)?[\](]', matches[0]))


def evidence_lines():
    if not EVIDENCE.exists():
        return {}
    entries = {}
    for number, line in enumerate(EVIDENCE.read_text(encoding='utf-8').splitlines(), 1):
        if not line.strip() or line.lstrip().startswith('#'):
            continue
        fields = line.split('\t', 5)
        if len(fields) != 6 or not all(field.strip() for field in fields) or tuple(fields[:4]) in entries:
            raise ValueError(f'{EVIDENCE}:{number}: malformed or duplicate evidence')
        entries[tuple(fields[:4])] = fields[4:]
    return entries


def verify_evidence(tag, quote, tags, notes):
    if tag not in tags:
        raise ValueError(f'evidence release {tag} must be a stable tag at or before the baseline')
    if tag not in notes:
        notes[tag] = release_files(tag, {NOTES}).get(NOTES, '')
    # A later release's note or an archived note cannot substantiate this release's date.
    heading = re.search(rf'(?m)^### {re.escape(tag)}(?:[ \t][^\n]*|\r?)\n', notes[tag])
    if heading:
        section = re.split(r'(?m)^#{1,3} ', notes[tag][heading.end():], maxsplit=1)[0]
        if quote in section.splitlines():
            return
    raise ValueError(f'evidence text is absent from the {tag} upgrade notes: {quote}')


def main(baseline):
    removals = []
    for line in sys.stdin:
        surface, declaration = line.rstrip('\n').split('\t', 1)
        _, scope, rest = declaration.split(maxsplit=2)
        if surface == 'csharp':
            coordinate, kind = rest.rsplit(maxsplit=1)
        else:
            coordinate, kind, *_ = rest.split(maxsplit=2)
        removals.append((surface, scope, coordinate, kind))
    tags = subprocess.check_output(['git', 'tag', '--list', '--sort=-version:refname', 'v*'], text=True).splitlines()
    tags = [tag for tag in tags if re.fullmatch(VERSION, tag)]
    if baseline not in tags:
        raise ValueError(f'cannot list the stable release tags starting at {baseline}')
    tags = tags[tags.index(baseline):]
    evidence = evidence_lines()
    source_tags = {}
    readers = {
        'npm': (lambda scope: f'frontend/packages/{scope.removeprefix("@devicechain/")}', npm_deprecated),
        'dcctl': (lambda _: CLI.rstrip('/'), dcctl_deprecated),
        'csharp': (lambda _: SDK.rstrip('/'), csharp_deprecated),
    }
    pending = [item for item in removals if item[0] in readers]
    for tag in tags:
        if not pending:
            break
        paths = {readers[surface][0](scope) for surface, scope, *_ in pending}
        files = release_files(tag, paths)
        still_deprecated = []
        for item in pending:
            surface, scope, coordinate, kind = item
            if readers[surface][1](files, scope, coordinate, kind):
                source_tags[item] = tag
                still_deprecated.append(item)
        pending = still_deprecated

    notes = {}
    for item in removals:
        surface, scope, coordinate, kind = item
        since = source_tags.get(item, '')
        problem = ''
        if not since:
            try:
                if item not in evidence:
                    raise ValueError(f'no source deprecation at {baseline} and missing reviewed evidence in {EVIDENCE}')
                since, quote = evidence[item]
                verify_evidence(since, quote, tags, notes)
            except ValueError as error:
                problem = str(error)
        print('\t'.join((surface, scope, coordinate, kind, since or '-', problem)))


if __name__ == '__main__':
    sys.stdin.reconfigure(encoding='utf-8')
    sys.stdout.reconfigure(encoding='utf-8', newline='\n')
    try:
        main(sys.argv[1])
    except (OSError, ValueError, tarfile.TarError, subprocess.CalledProcessError) as error:
        sys.exit(f'ERROR cannot read deprecation history: {error}')
