#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Replace three functions of web-ifc's math.h, found by signature and matching braces.

Usage: cut.py MATH_H FRAGMENT [--strip]
Nothing of the removed text is printed. With --strip the functions are only removed."""
import re
import sys

SIGNATURES = {
    "signOneZero": "static double signOneZero(double x)",
    "PlanePlaneIsect": "inline PlanePlaneIsectResult PlanePlaneIsect(const glm::dvec3& norm1, double d1, const glm::dvec3& norm2, double d2)",
    "DistancePointToLineSegment2D": "static double DistancePointToLineSegment2D(const glm::dvec2& v, const glm::dvec2& w, const glm::dvec2& p)",
}
CREDIT = re.compile(r"stack\s*overflow", re.I)
TOKEN = re.compile(r"//[^\n]*|/\*.*?\*/|\"(?:\\.|[^\"\\\n])*\"|'(?:\\.|[^'\\\n])*'|[{}]", re.S)


def signature_pattern(signature):
    words = re.findall(r"\w+|[^\w\s]", signature)
    return re.compile(r"(?<!\w)" + r"\s*".join(re.escape(w) for w in words))


def body_end(text, start):
    depth = 0
    for match in TOKEN.finditer(text, start):
        if match.group() == "{":
            depth += 1
        elif match.group() == "}":
            depth -= 1
            if depth == 0:
                return match.end()
    sys.exit("unbalanced braces")


def comment_start(lines_before):
    """Index of the first line of the comment block that belongs to the next line."""
    i = len(lines_before)
    while i and lines_before[i - 1].strip().startswith(("//", "/*", "*")):
        i -= 1
    if not any(CREDIT.search(line) for line in lines_before[i:]):
        # a credit comment set apart from its function by blank lines
        j = i
        while j and not lines_before[j - 1].strip():
            j -= 1
        k = j
        while k and lines_before[k - 1].strip().startswith(("//", "/*", "*")):
            k -= 1
        if any(CREDIT.search(line) for line in lines_before[k:j]):
            i = k
    return i


def main():
    path, fragment_path = sys.argv[1], sys.argv[2]
    strip = "--strip" in sys.argv[3:]
    text = open(path, encoding="utf-8", newline="").read()
    eol = "\r\n" if "\r\n" in text else "\n"
    parts = {}
    if not strip:
        fragment = open(fragment_path, encoding="utf-8").read().replace("\r\n", "\n")
        pieces = re.split(r"^//@@ (\w+)\n", fragment, flags=re.M)
        parts = dict(zip(pieces[1::2], pieces[2::2]))
        if set(parts) != set(SIGNATURES):
            sys.exit("fragment sections do not match the signatures")
    credits = len(CREDIT.findall(text))
    for name, signature in SIGNATURES.items():
        found = list(signature_pattern(signature).finditer(text))
        if len(found) != 1:
            sys.exit(f"{name}: signature found {len(found)} times")
        line_start = text.rfind("\n", 0, found[0].start()) + 1
        before = text[:line_start].splitlines(keepends=True)
        first = comment_start(before)
        start = sum(len(line) for line in before[:first])
        end = body_end(text, found[0].end())
        newline = text.find("\n", end)
        end = len(text) if newline < 0 else newline + 1
        removed = text[start:end]
        new = parts.get(name, "").rstrip("\n")
        new = new.replace("\n", eol) + eol if new else ""
        print(f"{name}: removed {removed.count(chr(10))} lines starting at line {len(before[:first]) + 1}, "
              f"{len(before) - first} of them above the signature, {len(CREDIT.findall(removed))} credit(s)")
        text = text[:start] + new + text[end:]
    print(f"credits in file: {credits} before, {len(CREDIT.findall(text))} after")
    open(path, "w", encoding="utf-8", newline="").write(text)


main()
