// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Fragment, useMemo, type ReactNode } from 'react';
import { fromMarkdown } from 'mdast-util-from-markdown';
import { css, fontVar, optString, spaceVar, WidgetFrame, type WidgetProps } from '@devicechain/widget-sdk';

type MarkdownNode = ReturnType<typeof fromMarkdown>['children'][number];
type Definitions = Map<string, string>;

function collectDefinitions(node: MarkdownNode, definitions: Definitions) {
  if (node.type === 'definition' && !definitions.has(node.identifier)) definitions.set(node.identifier, node.url);
  if ('children' in node) {
    for (const child of node.children) collectDefinitions(child, definitions);
  }
}

function httpsLink(url: string | undefined): string | undefined {
  if (!url || !/^https:\/\//i.test(url)) return undefined;
  try {
    const target = new URL(url);
    return target.protocol === 'https:' ? target.href : undefined;
  } catch {
    return undefined;
  }
}

const HEADINGS = ['h1', 'h2', 'h3', 'h4', 'h5', 'h6'] as const;
const block = { margin: `0 0 ${spaceVar(2)}` };
const list = { ...block, paddingInlineStart: spaceVar(4), listStylePosition: 'outside' } as const;

// The parser only produces data. Only these React elements are ever mounted, and
// the sole URL-bearing attribute is built by the HTTPS check after Markdown decoding.
function renderNode(node: MarkdownNode, definitions: Definitions): ReactNode {
  const children = 'children' in node
    ? node.children.map((child, i) => <Fragment key={i}>{renderNode(child, definitions)}</Fragment>)
    : undefined;
  switch (node.type) {
    case 'text': return node.value;
    case 'paragraph': return <p style={block}>{children}</p>;
    case 'heading': {
      const Heading = HEADINGS[node.depth - 1];
      return <Heading style={{ ...block, fontWeight: 600, fontSize: fontVar(node.depth < 3 ? 'lg' : 'md') }}>{children}</Heading>;
    }
    case 'emphasis': return <em>{children}</em>;
    case 'strong': return <strong>{children}</strong>;
    case 'inlineCode': return <code>{node.value}</code>;
    case 'code': return <pre style={{ ...block, whiteSpace: 'pre-wrap' }}><code>{node.value}</code></pre>;
    case 'blockquote': return <blockquote style={{ ...block, paddingInlineStart: spaceVar(3), borderInlineStart: `2px solid ${css('border')}` }}>{children}</blockquote>;
    case 'list': return node.ordered
      ? <ol start={node.start ?? undefined} style={{ ...list, listStyleType: 'decimal' }}>{children}</ol>
      : <ul style={{ ...list, listStyleType: 'disc' }}>{children}</ul>;
    case 'listItem': return <li>{children}</li>;
    case 'break': return <br />;
    case 'thematicBreak': return <hr style={block} />;
    case 'link':
    case 'linkReference': {
      const href = httpsLink(node.type === 'link' ? node.url : definitions.get(node.identifier));
      return href ? <a href={href} style={{ textDecoration: 'underline' }}>{children}</a> : children;
    }
    // Image alternatives are text. Other nodes, including raw HTML, are dropped.
    default: return 'alt' in node ? node.alt : null;
  }
}

export function Markdown({ widget }: WidgetProps<null>) {
  const title = optString(widget.options, 'title');
  const text = optString(widget.options, 'text') ?? '';
  const content = useMemo(() => {
    const tree = fromMarkdown(text);
    const definitions: Definitions = new Map();
    for (const node of tree.children) collectDefinitions(node, definitions);
    return tree.children.map((node, i) => <Fragment key={i}>{renderNode(node, definitions)}</Fragment>);
  }, [text]);

  return (
    <WidgetFrame title={title}>
      <div
        role="region"
        aria-label={title || 'Markdown'}
        tabIndex={0}
        style={{ height: '100%', overflow: 'auto', overflowWrap: 'anywhere', color: css('foreground'), fontSize: fontVar('md') }}
      >
        {content}
      </div>
    </WidgetFrame>
  );
}
