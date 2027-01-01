#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Puts DeviceChain's replacements into web-ifc's C++ sources.

Usage: apply.py WEB_IFC_DIR [--strip]
WEB_IFC_DIR is src/cpp/web-ifc of upstream's tree. Each function in FUNCTIONS is found by its
signature and matching braces, removed with the comment that credits its source, and replaced by
its section of replacements.h. Each function in REMOVED is cut the same way and replaced by nothing.
A function of FUNCTIONS without a section, or a section for any other function, stops the script
before anything is written. Each file in WHOLE_FILES is replaced by the file of that name beside
this script. Nothing of the removed text is printed. With --strip the code is only removed."""
import re
import sys
from pathlib import Path

MATH_H = "geometry/operations/boolean-utils/math.h"
FUNCTIONS = {
    (MATH_H, "signOneZero"): "static double signOneZero(double x)",
    (MATH_H, "PlanePlaneIsect"): "inline PlanePlaneIsectResult PlanePlaneIsect(const glm::dvec3& norm1, double d1, const glm::dvec3& norm2, double d2)",
    (MATH_H, "DistancePointToLineSegment2D"): "static double DistancePointToLineSegment2D(const glm::dvec2& v, const glm::dvec2& w, const glm::dvec2& p)",
    ("geometry/operations/boolean-utils/aabb.h", "Intersect"): "bool Intersect(const Vec& origin, const Vec& dir) const",
    ("geometry/operations/bim-geometry/aabb.cpp", "AABB::Intersect"): "bool AABB::Intersect(const Vec& origin, const Vec& dir) const",
}
# Cut without a replacement: nothing in web-ifc calls them.
REMOVED = {
    (MATH_H, "ToBary"): "static glm::dvec3 ToBary(const glm::dvec3& a, const glm::dvec3& b, const glm::dvec3& c, const glm::dvec3& pt)",
}
WHOLE_FILES = ["geometry/operations/boolean-utils/intersect-ray-tri.h"]
CREDIT = re.compile(r"stack\s*overflow|stack\s*exchange|wikipedia", re.I)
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


def cut_start(text, line_start):
    """Where to cut from: the function's line, or the earliest crediting comment that only
    whitespace and other comments separate from it."""
    comments = [m for m in TOKEN.finditer(text, 0, line_start) if m.group().startswith("/")]
    start, reach = line_start, line_start
    for comment in reversed(comments):
        if text[comment.end():reach].strip():
            break
        reach = comment.start()
        if CREDIT.search(comment.group()):
            start = text.rfind("\n", 0, reach) + 1
    return start


def replace_function(text, name, signature, new):
    found = list(signature_pattern(signature).finditer(text))
    if len(found) != 1:
        sys.exit(f"{name}: signature found {len(found)} times")
    start = cut_start(text, text.rfind("\n", 0, found[0].start()) + 1)
    end = body_end(text, found[0].end())
    newline = text.find("\n", end)
    end = len(text) if newline < 0 else newline + 1
    removed = text[start:end]
    eol = "\r\n" if "\r\n" in text else "\n"
    new = new.rstrip("\n")
    new = new.replace("\n", eol) + eol if new else ""
    print(f"{name}: removed {removed.count(chr(10))} lines starting at line {text.count(chr(10), 0, start) + 1}, "
          f"{len(CREDIT.findall(removed))} credit(s)")
    return text[:start] + new + text[end:]


def read(path):
    with open(path, encoding="utf-8", newline="") as file:
        return file.read()


def write(path, text):
    with open(path, "w", encoding="utf-8", newline="") as file:
        file.write(text)


def main():
    root, here = Path(sys.argv[1]), Path(__file__).resolve().parent
    strip = "--strip" in sys.argv[2:]
    parts = {}
    if not strip:
        pieces = re.split(r"^//@@ (\S+) (\S+)\n", read(here / "replacements.h").replace("\r\n", "\n"), flags=re.M)
        parts = {(path, name): body for path, name, body in zip(pieces[1::3], pieces[2::3], pieces[3::3])}
        if set(parts) != set(FUNCTIONS):
            sys.exit("the sections of replacements.h do not match the functions to replace")
    cuts = {**FUNCTIONS, **REMOVED}
    for path in dict.fromkeys(path for path, _ in cuts):
        text = read(root / path)
        for (of, name), signature in cuts.items():
            if of == path:
                text = replace_function(text, name, signature, parts.get((of, name), ""))
        write(root / path, text)
    for path in WHOLE_FILES:
        if not (root / path).is_file():
            sys.exit(f"{path}: not there to replace")
        write(root / path, "" if strip else read(here / Path(path).name).replace("\r\n", "\n"))
        print(f"{path}: {'emptied' if strip else 'replaced whole'}")


main()
