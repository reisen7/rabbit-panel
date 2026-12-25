import { describe, expect, it } from 'vitest'
import { suggestComposeProjectName, validateComposeProjectName } from '@/features/compose/projectName'

describe('validateComposeProjectName', () => {
  it('rejects empty and whitespace-only names as required', () => {
    expect(validateComposeProjectName('')).toBe('required')
    expect(validateComposeProjectName('   ')).toBe('required')
  })

  it('rejects characters the Compose form does not allow, including dots', () => {
    expect(validateComposeProjectName('my.project')).toBe('invalid')
    expect(validateComposeProjectName('a b')).toBe('invalid')
    expect(validateComposeProjectName('../x')).toBe('invalid')
  })

  it('accepts letters, digits, underscore and dash after trimming', () => {
    expect(validateComposeProjectName(' web_app-01 ')).toBeNull()
  })
})

describe('suggestComposeProjectName', () => {
  it('strips the leading slash and replaces invalid runs with a dash', () => {
    expect(suggestComposeProjectName('/my app.v2')).toBe('my-app-v2')
  })

  it('falls back when nothing valid remains', () => {
    expect(suggestComposeProjectName('/@@@')).toBe('container-export')
    expect(suggestComposeProjectName('')).toBe('container-export')
  })

  it('always produces a name the validator accepts', () => {
    for (const raw of ['/web', 'Web.App_01', '日本語', '---', 'a/b/c']) {
      expect(validateComposeProjectName(suggestComposeProjectName(raw))).toBeNull()
    }
  })
})
