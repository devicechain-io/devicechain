// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import React from 'react';
import useBrokenLinks from '@docusaurus/useBrokenLinks';
import MDXComponents from '@theme-original/MDXComponents';

function ReleaseNoteAnchor({id}: {id: string}) {
  // Retired release sections keep their fragment targets without adding visible headings.
  useBrokenLinks().collectAnchor(id);
  return <span id={id} />;
}

export default {...MDXComponents, ReleaseNoteAnchor};
