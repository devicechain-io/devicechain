// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync, readdirSync } from 'node:fs';
import { join, relative } from 'node:path';
import { parse } from '@babel/parser';
import { traverse } from '@babel/types';

const nativeElements = new Set(['button', 'textarea', 'select', 'details', 'summary', 'progress', 'meter', 'datalist', 'dialog', 'title']);
const nativeTypes = new Set(['date', 'datetime-local', 'time', 'month', 'week', 'number', 'range', 'color', 'checkbox', 'radio']);
const nativeCalls = new Set(['confirm', 'alert', 'prompt']);
const primitives = new Set(['base.tsx', 'modal.tsx']);

export function nativeControls(source: string): string[] {
  const findings: string[] = [];
  const ast = parse(source, { sourceType: 'module', plugins: ['jsx', 'typescript'] });
  traverse(ast, (node, ancestors) => {
    const line = node.loc?.start.line;
    if (node.type === 'JSXOpeningElement' && node.name.type === 'JSXIdentifier' && /^[a-z]/.test(node.name.name)) {
      const element = node.name.name;
      if (nativeElements.has(element)) findings.push(`${line} <${element}>`);
      for (const attr of node.attributes) {
        if (attr.type !== 'JSXAttribute' || attr.name.type !== 'JSXIdentifier') continue;
        const key = attr.name.name;
        const value = attr.value?.type === 'JSXExpressionContainer' ? attr.value.expression : attr.value;
        if (key === 'title' || key === 'list') findings.push(`${line} ${key}`);
        if (element === 'input' && key === 'type' && value?.type === 'StringLiteral' && nativeTypes.has(value.value)) {
          findings.push(`${line} <input type="${value.value}">`);
        }
        if (element === 'input' && key === 'type' && value?.type !== 'StringLiteral') findings.push(`${line} dynamic input type`);
      }
    }
    if (node.type === 'MemberExpression' && node.object.type === 'Identifier' &&
        (node.object.name === 'window' || node.object.name === 'globalThis')) {
      const property = node.property.type === 'Identifier' ? node.property.name
        : node.property.type === 'StringLiteral' ? node.property.value : '';
      if (!nativeCalls.has(property)) return;
      // Babel 8 represents qualified TypeScript heritage names as member expressions.
      if (ancestors.some(({ node, key }) => key === 'expression' &&
          (node.type === 'TSClassImplements' || node.type === 'TSInterfaceHeritage'))) return;
      findings.push(`${line} ${node.object.name}.${property}`);
    }
  });
  return findings;
}

export function scanNativeControls(root: string) {
  return readdirSync(root, { recursive: true, encoding: 'utf8' }).flatMap((path) => {
    const file = path.replace(/\\/g, '/');
    if (!/\.[jt]sx?$/.test(file) || /\.test\.[jt]sx?$/.test(file) || file.endsWith('.d.ts')) return [];
    // The primitive library owns the semantic elements behind its custom surfaces.
    if (file.startsWith('controls/') && primitives.has(file.slice('controls/'.length))) return [];
    const full = join(root, path);
    return nativeControls(readFileSync(full, 'utf8')).map((finding) => `${relative(root, full)}:${finding}`);
  });
}
