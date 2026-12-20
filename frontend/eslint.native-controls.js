// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Workspace configs adopt these restrictions as their existing call sites move
// to the component libraries. Keep the selectors and guidance in one place.
const elementMessages = {
  select: 'Use the themed Select or Combobox.',
  input: 'Use the component library for inputs, including Checkbox, RadioGroup, ColorPicker and FilePicker.',
  textarea: 'Use the themed Textarea.',
  button: 'Use Button, IconButton, ToggleButton or SegmentedControl from the component library.',
  details: 'Use Disclosure from the component library.',
  summary: 'Use the Disclosure label from the component library.',
  progress: 'Use Progress from the component library.',
  meter: 'Use a themed indicator from the component library.',
};

export function nativeElements(tags) {
  return tags.map(tag => ({
    selector: `:matches(JSXOpeningElement[name.name="${tag}"], CallExpression:matches([callee.name="createElement"], [callee.property.name="createElement"]) > Literal.arguments:first-child[value="${tag}"])`,
    message: elementMessages[tag] ?? `Use the component library instead of <${tag}>.`,
  }));
}

export function nativeInputTypes(types, message) {
  const values = `/^(${types.join('|')})$/`;
  return {
    selector: `JSXAttribute[name.name="type"] :matches(Literal[value=${values}], TemplateElement[value.cooked=${values}])`,
    message,
  };
}

export const nativeTitles = [
  {
    selector: 'JSXOpeningElement[name.name=/^[a-z]/][name.name!="iframe"] > JSXAttribute[name.name="title"]',
    message: 'Use the component library tooltip for hints. Keep title on iframes for their accessible name.',
  },
  {
    selector: 'JSXOpeningElement[name.name=/^(Button|IconButton|ToggleButton|Badge|Link|NavLink|RadioGroupItem|BroadcastButton|TextField|Slider)$/] > JSXAttribute[name.name="title"]',
    message: 'Use the component library tooltip. This control forwards title to the DOM.',
  },
];

export const browserDialogs = {
  // ESLint resolves member access through its scope, so declare the browser
  // objects explicitly. Local bindings such as useConfirm's confirm still work.
  languageOptions: { globals: { window: 'readonly', self: 'readonly', globalThis: 'readonly' } },
  rules: {
    'no-restricted-globals': ['error', {
      checkGlobalObject: true,
      globals: [
        { name: 'confirm', message: 'Use the component library confirmation dialog.' },
        { name: 'alert', message: 'Use the component library dialog or status feedback.' },
        { name: 'prompt', message: 'Use the component library dialog and input.' },
      ],
    }],
  },
};

const browserDrawnControls = [
  ...nativeElements(['select', 'option', 'optgroup', 'details', 'summary', 'progress', 'meter', 'datalist', 'dialog']),
  nativeInputTypes(
    ['date', 'datetime-local', 'time', 'month', 'week', 'number', 'range', 'color', 'checkbox', 'radio', 'file'],
    'Use the themed control from the component library.',
  ),
];

export function nativeControlRules(files, { components = [], harnesses = [] } = {}) {
  const ignores = ['**/*.test.{ts,tsx}'];
  const syntax = restrictions => ({ 'no-restricted-syntax': ['error', ...restrictions] });
  return [
    { ...browserDialogs, files, ignores },
    {
      files,
      ignores,
      rules: syntax([...nativeTitles, ...browserDrawnControls, ...nativeElements(['input', 'textarea', 'button'])]),
    },
    ...components.map(file => ({ files: [file], ignores, rules: syntax([...nativeTitles, ...browserDrawnControls]) })),
    ...harnesses.map(file => ({ files: [file], ignores, rules: syntax(nativeTitles) })),
  ];
}
