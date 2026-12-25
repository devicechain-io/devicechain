// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'

import { TruncatedText } from './tooltip'

const widths = (scroll: number, client: number) => {
  Object.defineProperty(HTMLElement.prototype, 'scrollWidth', { configurable: true, get: () => scroll })
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => client })
}

afterEach(() => {
  cleanup()
  delete (HTMLElement.prototype as unknown as Record<string, unknown>).scrollWidth
  delete (HTMLElement.prototype as unknown as Record<string, unknown>).clientWidth
})

describe('TruncatedText', () => {
  it('is a tab stop while the text is cut off', () => {
    widths(300, 100)
    render(<TruncatedText>A long label that does not fit</TruncatedText>)
    expect(screen.getByText('A long label that does not fit').getAttribute('tabindex')).toBe('0')
  })

  it('is not a tab stop when the text fits', () => {
    widths(80, 100)
    render(<TruncatedText>Short</TruncatedText>)
    expect(screen.getByText('Short').hasAttribute('tabindex')).toBe(false)
  })
})
