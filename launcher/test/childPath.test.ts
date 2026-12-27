import { describe, expect, it } from 'vitest'
import { buildChildEnv, buildSearchPath } from '../src/main/childEnv'

const GUI_PATH = '/usr/bin:/bin:/usr/sbin:/sbin'
const everything = () => true
const only = (...dirs: string[]) => (d: string) => dirs.includes(d)

describe('buildSearchPath', () => {
  it('appends the Homebrew folders that exist on macOS', () => {
    const p = buildSearchPath({ platform: 'darwin', inherited: GUI_PATH, exists: everything })
    expect(p).toBe(`${GUI_PATH}:/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/local/sbin`)
  })

  it('skips folders that do not exist (Intel layout)', () => {
    const p = buildSearchPath({ platform: 'darwin', inherited: GUI_PATH, exists: only('/usr/local/bin', '/usr/local/sbin') })
    expect(p).toBe(`${GUI_PATH}:/usr/local/bin:/usr/local/sbin`)
  })

  it('adds nothing when no Homebrew folder exists', () => {
    expect(buildSearchPath({ platform: 'darwin', inherited: GUI_PATH, exists: () => false })).toBe(GUI_PATH)
  })

  it('does not duplicate a folder that the PATH already has, and keeps its place', () => {
    const p = buildSearchPath({ platform: 'darwin', inherited: '/usr/local/bin:/usr/bin', exists: everything })
    expect(p).toBe('/usr/local/bin:/usr/bin:/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/sbin')
  })

  it('leaves Linux and Windows alone, and never asks the file system', () => {
    const boom = () => {
      throw new Error('exists must not be called')
    }
    expect(buildSearchPath({ platform: 'linux', inherited: GUI_PATH, exists: boom })).toBe(GUI_PATH)
    expect(buildSearchPath({ platform: 'win32', inherited: 'C:\\Windows;C:\\Tools', exists: boom })).toBe('C:\\Windows;C:\\Tools')
  })

  it('puts the user folders first, then the inherited ones, then Homebrew', () => {
    const p = buildSearchPath({ platform: 'darwin', inherited: GUI_PATH, user: '/opt/tools/bin:/usr/bin', exists: only('/opt/homebrew/bin') })
    expect(p).toBe(`/opt/tools/bin:/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin`)
  })

  it('lets a user entry for a Homebrew folder win its place', () => {
    const p = buildSearchPath({ platform: 'darwin', inherited: GUI_PATH, user: '/opt/homebrew/bin', exists: only('/opt/homebrew/bin') })
    expect(p).toBe(`/opt/homebrew/bin:${GUI_PATH}`)
  })

  it('drops empty entries and works without an inherited PATH', () => {
    expect(buildSearchPath({ platform: 'linux', user: '/a::/b:' })).toBe('/a:/b')
    expect(buildSearchPath({ platform: 'darwin', exists: only('/opt/homebrew/bin') })).toBe('/opt/homebrew/bin')
  })
})

describe('buildChildEnv PATH', () => {
  it('extends the inherited PATH with the user PATH instead of replacing it', () => {
    const env = buildChildEnv({ PATH: GUI_PATH, HOME: '/h' }, { PATH: '/opt/x/bin' }, {}, 'linux')
    expect(env).toEqual({ PATH: `/opt/x/bin:${GUI_PATH}`, HOME: '/h' })
  })

  it('adds Homebrew on macOS even when the user sets no PATH', () => {
    const env = buildChildEnv({ PATH: GUI_PATH }, {}, {}, 'darwin', only('/opt/homebrew/bin'))
    expect(env.PATH).toBe(`${GUI_PATH}:/opt/homebrew/bin`)
  })

  it('orders user, inherited, Homebrew on macOS', () => {
    const env = buildChildEnv({ PATH: GUI_PATH }, { PATH: '/opt/x/bin' }, {}, 'darwin', everything)
    expect(env.PATH.split(':').slice(0, 2)).toEqual(['/opt/x/bin', '/usr/bin'])
    expect(env.PATH.endsWith('/usr/local/sbin')).toBe(true)
  })

  it('keeps the case of the inherited name on Windows and uses ;', () => {
    const env = buildChildEnv({ Path: 'C:\\Windows' }, { PATH: 'D:\\Tools' }, {}, 'win32')
    expect(env).toEqual({ Path: 'D:\\Tools;C:\\Windows' })
  })

  it('sets no PATH when there is none to give', () => {
    expect(buildChildEnv({}, {}, {}, 'linux')).toEqual({})
  })
})
