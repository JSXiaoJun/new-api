/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { assert, describe, test } from 'vitest'

import { parseHeaderNavModules } from '@/lib/nav-modules'

import { buildTopNavLinks } from '../use-top-nav-links'

describe('top navigation links', () => {
  test('places a configured infinite canvas link immediately after gallery', () => {
    const links = buildTopNavLinks({
      t: (key) => key,
      modules: parseHeaderNavModules(undefined),
      docsLink: 'https://docs.example.com',
      galleryLink: 'https://gallery.example.com',
      infiniteCanvasLink: 'https://canvas.example.com',
      ccTraceEnabled: false,
      isAuthed: false,
      isAdmin: false,
      hasPaid: false,
    })

    const galleryIndex = links.findIndex((link) => link.title === 'Gallery')
    assert.notEqual(galleryIndex, -1)
    assert.deepEqual(links[galleryIndex + 1], {
      title: 'Infinite Canvas',
      href: 'https://canvas.example.com',
      external: true,
    })
  })

  test('omits infinite canvas when no link is configured', () => {
    const links = buildTopNavLinks({
      t: (key) => key,
      modules: parseHeaderNavModules(undefined),
      galleryLink: 'https://gallery.example.com',
      infiniteCanvasLink: '',
      ccTraceEnabled: false,
      isAuthed: false,
      isAdmin: false,
      hasPaid: false,
    })

    assert.equal(
      links.some((link) => link.title === 'Infinite Canvas'),
      false
    )
  })

  test('places the service status link after rankings', () => {
    const links = buildTopNavLinks({
      t: (key) => key,
      modules: parseHeaderNavModules(undefined),
      galleryLink: '',
      infiniteCanvasLink: '',
      ccTraceEnabled: false,
      isAuthed: false,
      isAdmin: false,
      hasPaid: false,
    })

    const rankingsIndex = links.findIndex((link) => link.href === '/rankings')
    assert.deepEqual(links[rankingsIndex + 1], {
      title: 'Service Status',
      href: '/status',
      requiresAuth: false,
    })
  })

  test('hides an administrator-only service status link from users', () => {
    const modules = parseHeaderNavModules(
      JSON.stringify({
        status: { enabled: true, requireAuth: true, adminOnly: true },
      })
    )
    const options = {
      t: (key: string) => key,
      modules,
      galleryLink: '',
      infiniteCanvasLink: '',
      ccTraceEnabled: false,
      isAuthed: true,
      hasPaid: false,
    }

    const userLinks = buildTopNavLinks({ ...options, isAdmin: false })
    const adminLinks = buildTopNavLinks({ ...options, isAdmin: true })

    assert.equal(
      userLinks.some((link) => link.href === '/status'),
      false
    )
    assert.equal(
      adminLinks.some((link) => link.href === '/status'),
      true
    )
  })

  test('shows the gold after-sales link after About only to paid users', () => {
    const unpaidLinks = buildTopNavLinks({
      t: (key) => key,
      modules: parseHeaderNavModules(undefined),
      galleryLink: '',
      infiniteCanvasLink: '',
      ccTraceEnabled: false,
      isAuthed: true,
      isAdmin: false,
      hasPaid: false,
    })
    assert.equal(
      unpaidLinks.some((link) => link.href === '/after-sales'),
      false
    )

    const paidLinks = buildTopNavLinks({
      t: (key) => key,
      modules: parseHeaderNavModules(undefined),
      galleryLink: '',
      infiniteCanvasLink: '',
      ccTraceEnabled: false,
      isAuthed: true,
      isAdmin: false,
      hasPaid: true,
    })
    const aboutIndex = paidLinks.findIndex((link) => link.href === '/about')
    assert.deepEqual(paidLinks[aboutIndex + 1], {
      title: 'After-sales',
      href: '/after-sales',
      accent: 'gold',
    })
  })

  test('places CC Trace immediately before About only when configured', () => {
    const baseOptions = {
      t: (key: string) => key,
      modules: parseHeaderNavModules(undefined),
      galleryLink: '',
      infiniteCanvasLink: '',
      isAuthed: false,
      isAdmin: false,
      hasPaid: false,
    }

    const disabledLinks = buildTopNavLinks({
      ...baseOptions,
      ccTraceEnabled: false,
    })
    assert.equal(
      disabledLinks.some((link) => link.href === '/cc-trace'),
      false
    )

    const enabledLinks = buildTopNavLinks({
      ...baseOptions,
      ccTraceEnabled: true,
    })
    const aboutIndex = enabledLinks.findIndex((link) => link.href === '/about')
    assert.deepEqual(enabledLinks[aboutIndex - 1], {
      title: 'CC Trace',
      href: '/cc-trace',
    })
  })
})
