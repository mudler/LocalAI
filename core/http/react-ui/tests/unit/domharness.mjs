// A jsdom page for tests that mount a component and act on it. Import it before
// react-dom, which reads the globals when it loads.
import { JSDOM } from 'jsdom'
import React, { act } from 'react'

const dom = new JSDOM('<!doctype html><body></body>', { url: 'http://localhost/' })
for (const key of ['window', 'document', 'HTMLElement', 'HTMLInputElement', 'HTMLTextAreaElement', 'HTMLSelectElement', 'Node', 'Event', 'MutationObserver', 'getComputedStyle', 'localStorage']) {
  globalThis[key] = key === 'window' ? dom.window : dom.window[key]
}
dom.window.HTMLElement.prototype.scrollIntoView = () => {}
globalThis.requestAnimationFrame = fn => setTimeout(fn, 0)
globalThis.cancelAnimationFrame = id => clearTimeout(id)
globalThis.IS_REACT_ACT_ENVIRONMENT = true
const { createRoot } = await import('react-dom/client')

export const settle = () => act(async () => { await new Promise(r => setTimeout(r, 0)) })

export async function mount(element) {
  const el = document.createElement('div')
  document.body.appendChild(el)
  const root = createRoot(el)
  await act(async () => root.render(element))
  await settle()
  const close = async () => {
    if (!open.delete(close)) return
    await act(async () => root.unmount())
    el.remove()
  }
  open.add(close)
  return close
}

// A failed assertion skips the close of its test, and a mounted page keeps
// timers that hold the process open. Run this after each test.
const open = new Set()
export async function closeAll() {
  for (const close of [...open]) await close()
}

export const $ = selector => document.querySelector(selector)
export const button = text => [...document.querySelectorAll('button')].find(b => b.textContent.trim() === text)

export async function click(node) {
  await act(async () => node.click())
  await settle()
}

// React tracks the value of a field, so it is set through the prototype.
export async function type(node, value) {
  const proto = Object.getPrototypeOf(node)
  await act(async () => {
    Object.getOwnPropertyDescriptor(proto, 'value').set.call(node, value)
    node.dispatchEvent(new dom.window.Event(node.tagName === 'SELECT' ? 'change' : 'input', { bubbles: true }))
  })
  await settle()
}

export { React, act }
