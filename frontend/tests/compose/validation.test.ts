import { describe, expect, it } from 'vitest'
import {
  extractComposeEnvVars,
  maskDotEnvSecrets,
  parseDotEnv,
  sanitizeComposeYamlForAi,
  stripDotEnvValues,
  validateComposeYaml,
} from '@/features/compose/validation'

describe('parseDotEnv', () => {
  it('parses plain assignments, ignores blanks and comments, and supports export', () => {
    expect(
      parseDotEnv(['', '  # comment', 'FOO=bar', 'export BAZ=qux', 'EMPTY=', '  SPACED = value  '].join('\n')),
    ).toEqual({ FOO: 'bar', BAZ: 'qux', EMPTY: '', SPACED: 'value' })
  })

  it('strips unquoted inline comments only when preceded by whitespace', () => {
    expect(parseDotEnv('FOO=bar # trailing\nHASH=a#b\nTABS=x\t# note\nONLY=#hash')).toEqual({
      FOO: 'bar',
      HASH: 'a#b',
      TABS: 'x',
      ONLY: '#hash',
    })
  })

  it('keeps single-quoted values literal', () => {
    expect(parseDotEnv("SINGLE='a # b \\n literal' # ignored\nQ=''")).toEqual({
      SINGLE: 'a # b \\n literal',
      Q: '',
    })
  })

  it('unescapes double-quoted newlines, quotes and backslashes', () => {
    expect(parseDotEnv('DQ="line1\\nline2 \\"quoted\\" \\\\ \\t" # ignored')).toEqual({
      DQ: 'line1\nline2 "quoted" \\ \\t',
    })
  })

  it('splits on the first equals sign and skips malformed keys', () => {
    expect(parseDotEnv('URL=postgres://u:p@h/db?x=1\nbad key=1\n=NOKEY\nNOEQUALS\n=value')).toEqual({
      URL: 'postgres://u:p@h/db?x=1',
    })
  })

  it('handles CRLF input and later duplicate keys', () => {
    expect(parseDotEnv('A=1\r\nA=2\r\nB=3\r\n')).toEqual({ A: '2', B: '3' })
  })

  it('keeps multiline double and single quoted values under one key', () => {
    const input = [
      'CERT="line1',
      'FOO=bar',
      'line3"',
      'NEXT=ok',
      "SINGLE='a",
      'INNER=value',
      "b'",
      'AFTER=done',
    ].join('\n')
    expect(parseDotEnv(input)).toEqual({
      CERT: 'line1\nFOO=bar\nline3',
      NEXT: 'ok',
      SINGLE: 'a\nINNER=value\nb',
      AFTER: 'done',
    })
    expect(stripDotEnvValues(input)).toBe('CERT=\nNEXT=\nSINGLE=\nAFTER=')
  })

  it("keeps escaped single quotes inside one multiline assignment and masks it", () => {
    const input = "NOTE='can\\'t split\nDemoValue=='"
    expect(stripDotEnvValues(input)).toBe('NOTE=')
    expect(stripDotEnvValues(input)).not.toContain('DemoValue=')

    const secretInput = "DB_PASSWORD='can\\'t split\nDemoValue=='"
    expect(maskDotEnvSecrets(secretInput)).toBe('DB_PASSWORD=••••••••')
    expect(maskDotEnvSecrets(secretInput)).not.toContain('DemoValue')
  })

  it('excludes ambiguous keys after unclosed or malformed assignments', () => {
    expect(stripDotEnvValues('BAD KEY=secret\nDemoValue==')).toBe('')
    expect(stripDotEnvValues('CERT="unclosed\nDemoValue==')).toBe('')
  })

  it('excludes stray continuation lines after malformed quoted values', () => {
    expect(stripDotEnvValues("NOTE='can't split\nDemoValue=='")).toBe('')
    expect(stripDotEnvValues("APP_ENV=prod\nNOTE='can't split\nDemoValue=='")).toBe('APP_ENV=')
    expect(stripDotEnvValues('APP_ENV=prod\nSTRAY_LINE\nDemoValue==')).toBe('APP_ENV=')
  })

  it('keeps valid escaped, commented and multiline quoted values', () => {
    expect(stripDotEnvValues("NOTE='can\\'t split\nDemoValue=='")).toBe('NOTE=')
    expect(stripDotEnvValues("NOTE='val' # comment")).toBe('NOTE=')
  })
})

describe('extractComposeEnvVars', () => {
  it('collects bare and braced required variables in first-seen order', () => {
    expect(
      extractComposeEnvVars(['image: ${IMAGE}', 'ports: $PORT', 'again: ${IMAGE}'].join('\n')),
    ).toEqual({ required: ['IMAGE', 'PORT'], optional: [] })
  })

  it('treats error forms as required and default/alt forms as optional', () => {
    const yaml = [
      'a: ${REQ_ERR:?missing}',
      'b: ${REQ_Q?missing}',
      'c: ${OPT_COLON_DASH:-fallback}',
      'd: ${OPT_DASH-fallback}',
      'e: ${OPT_COLON_PLUS:+alt}',
      'f: ${OPT_PLUS+alt}',
    ].join('\n')
    expect(extractComposeEnvVars(yaml)).toEqual({
      required: ['REQ_ERR', 'REQ_Q'],
      optional: ['OPT_COLON_DASH', 'OPT_DASH', 'OPT_COLON_PLUS', 'OPT_PLUS'],
    })
  })

  it('ignores escaped dollar runs based on parity', () => {
    const yaml = [
      'a: $$ESCAPED',
      'b: $${ESCAPED_BRACED}',
      'c: $$$TRIPLE',
      'd: $$$${QUAD}',
      'e: $$$${QUAD} $ODD',
    ].join('\n')
    expect(extractComposeEnvVars(yaml)).toEqual({ required: ['TRIPLE', 'ODD'], optional: [] })
  })

  it('ignores full-line comments including indented ones', () => {
    const yaml = ['# ${COMMENTED}', '   # $ALSO_COMMENTED', 'value: ${REAL}'].join('\n')
    expect(extractComposeEnvVars(yaml)).toEqual({ required: ['REAL'], optional: [] })
  })

  it('ignores invalid variable names and malformed interpolations', () => {
    const yaml = ['a: ${1BAD}', 'b: ${}', 'c: $123', 'd: foo$bar', 'e: ${UNCLOSED'].join('\n')
    expect(extractComposeEnvVars(yaml)).toEqual({ required: ['bar'], optional: [] })
  })

  it('promotes a variable to required when any usage omits a default', () => {
    const yaml = ['a: ${MIXED:-default}', 'b: ${MIXED}'].join('\n')
    expect(extractComposeEnvVars(yaml)).toEqual({ required: ['MIXED'], optional: [] })
  })

  it('does not treat optional usages as required', () => {
    const yaml = ['a: ${ONLY_DEFAULT:-x}', 'b: $OTHER'].join('\n')
    expect(extractComposeEnvVars(yaml)).toEqual({ required: ['OTHER'], optional: ['ONLY_DEFAULT'] })
  })
})

describe('validateComposeYaml', () => {
  const validCompose = [
    'services:',
    '  web:',
    '    image: ${IMAGE}',
    '    environment:',
    '      TOKEN: ${TOKEN:-dev}',
  ].join('\n')

  it('reports an empty compose file as invalid_root', () => {
    expect(validateComposeYaml('   \n')).toEqual({
      valid: false,
      errors: [
        { severity: 'error', code: 'invalid_root', message: 'Compose file is empty' },
      ],
      warnings: [],
      referencedVars: [],
      missingVars: [],
    })
  })

  it('reports YAML syntax errors with line and column positions', () => {
    const result = validateComposeYaml('services:\n  web:\n    image: [unclosed\n')
    expect(result.valid).toBe(false)
    expect(result.errors.length).toBeGreaterThan(0)
    expect(result.errors[0]).toMatchObject({ severity: 'error', code: 'yaml_syntax' })
    expect(result.errors[0].line).toBeTypeOf('number')
    expect(result.errors[0].column).toBeTypeOf('number')
  })

  it.each([
    ['- just a list\n', 'array root'],
    ['plain string\n', 'scalar root'],
    ['# only a comment\n', 'null root'],
  ])('rejects non-object root (%s)', (yaml) => {
    const result = validateComposeYaml(yaml)
    expect(result.valid).toBe(false)
    expect(result.errors.some((issue) => issue.code === 'invalid_root')).toBe(true)
    expect(result.errors.every((issue) => issue.severity === 'error')).toBe(true)
  })

  it('warns without failing when services is missing, empty, or not a mapping', () => {
    for (const yaml of ['version: "3"\n', 'services: {}\n', 'services: []\n', 'services: nope\n']) {
      const result = validateComposeYaml(yaml)
      expect(result.valid).toBe(true)
      expect(result.errors).toEqual([])
      expect(result.warnings).toContainEqual(
        expect.objectContaining({ severity: 'warning', code: 'missing_services' }),
      )
    }
  })

  it('accepts valid compose with all required vars defined in env', () => {
    const result = validateComposeYaml(validCompose, 'IMAGE=nginx\n')
    expect(result).toEqual({
      valid: true,
      errors: [],
      warnings: [],
      referencedVars: ['IMAGE', 'TOKEN'],
      missingVars: [],
    })
  })

  it('warns about missing required vars without blocking validity and respects defaults', () => {
    const result = validateComposeYaml(validCompose, 'TOKEN=abc\n')
    expect(result.valid).toBe(true)
    expect(result.errors).toEqual([])
    expect(result.referencedVars).toEqual(['IMAGE', 'TOKEN'])
    expect(result.missingVars).toEqual(['IMAGE'])
    expect(result.warnings).toEqual([
      {
        severity: 'warning',
        code: 'undefined_env_var',
        message: 'Environment variable IMAGE is not defined',
      },
    ])
  })

  it('treats a variable defined as empty as defined', () => {
    const result = validateComposeYaml('services:\n  web:\n    image: ${IMAGE}\n', 'IMAGE=\n')
    expect(result.missingVars).toEqual([])
  })

  it('does not count escaped dollars or comments as references', () => {
    const yaml = ['# ${COMMENTED}', 'services:', '  web:', '    image: $$LITERAL'].join('\n')
    const result = validateComposeYaml(yaml)
    expect(result.valid).toBe(true)
    expect(result.referencedVars).toEqual([])
    expect(result.missingVars).toEqual([])
  })
})

describe('maskDotEnvSecrets', () => {
  it('masks credentials in ordinary URL fields but keeps public URLs and ports visible', () => {
    const input = [
      'DATABASE_URL=postgres://admin:s3cr3t@db:5432/app',
      'REDIS_URI=redis://:pass123@127.0.0.1:6379/0',
      'export CONNECTION="postgres://user:pass@db/app" # keep',
      'APP_URL=https://example.com',
      'PORT=8080',
    ].join('\n')
    expect(maskDotEnvSecrets(input)).toBe([
      'DATABASE_URL=••••••••',
      'REDIS_URI=••••••••',
      'export CONNECTION=•••••••• # keep',
      'APP_URL=https://example.com',
      'PORT=8080',
    ].join('\n'))
  })

  it('masks sensitive keys case-insensitively while preserving keys and comments', () => {
    const input = [
      '# database settings',
      'DB_PASSWORD=supersecret',
      'api_key = abc123',
      'export GITHUB_TOKEN=ghp_xyz',
      'AUTH_HEADER=Bearer x',
      'PLAIN=visible',
      '',
      'APP_NAME=demo',
    ].join('\n')
    expect(maskDotEnvSecrets(input)).toBe(
      [
        '# database settings',
        'DB_PASSWORD=••••••••',
        'api_key = ••••••••',
        'export GITHUB_TOKEN=••••••••',
        'AUTH_HEADER=••••••••',
        'PLAIN=visible',
        '',
        'APP_NAME=demo',
      ].join('\n'),
    )
  })

  it('keeps empty values and empty quoted values empty', () => {
    expect(maskDotEnvSecrets('SECRET=\nAPI_KEY=""\nTOKEN=\' \'\nPWD=   ')).toBe(
      'SECRET=\nAPI_KEY=""\nTOKEN=\' \'\nPWD=   ',
    )
  })

  it('masks quoted secrets and preserves inline comments', () => {
    expect(maskDotEnvSecrets('PASSWORD="my secret" # keep me\nTOKEN=\'abc#def\' # note\nKEY=plain # c')).toBe(
      'PASSWORD=•••••••• # keep me\nTOKEN=•••••••• # note\nKEY=•••••••• # c',
    )
  })

  it('preserves CRLF line endings and trailing newline', () => {
    expect(maskDotEnvSecrets('SECRET=abc\r\nPLAIN=x\r\n')).toBe('SECRET=••••••••\r\nPLAIN=x\r\n')
  })

  it('ignores comments and lines without assignments', () => {
    const input = '# SECRET=abc\n\n  # TOKEN=xyz\nNOT_AN_ASSIGNMENT\n'
    expect(maskDotEnvSecrets(input)).toBe(input)
  })

  it('masks multiline quoted secrets without exposing inner assignments', () => {
    const input = 'CERT="line1\nFOO=bar\nline3"\nPLAIN=x\n'
    expect(maskDotEnvSecrets(input)).toBe('CERT=••••••••\nPLAIN=x\n')
  })
})

describe('sanitizeComposeYamlForAi', () => {
  it('redacts healthcheck array secrets', () => {
    const yaml = [
      'services:',
      '  app:',
      '    image: nginx',
      '    healthcheck:',
      '      test: ["CMD", "redis-cli", "--requirepass", "hc-secret"]',
      '      retries: 3',
    ].join('\n')
    const sanitized = sanitizeComposeYamlForAi(yaml)
    expect(sanitized).not.toBeNull()
    expect(sanitized).not.toContain('hc-secret')
    expect(sanitized).toContain('[REDACTED]')
  })

  it('redacts healthcheck and environment merge-key aliases', () => {
    const yaml = [
      'x-health: &health',
      '  test: ["CMD", "tool", "--password", "DemoValue"]',
      'x-env: &env',
      '  PLAIN: env-secret',
      'services:',
      '  app:',
      '    image: alpine',
      '    environment:',
      '      <<: *env',
      '    healthcheck:',
      '      <<: *health',
    ].join('\n')
    const sanitized = sanitizeComposeYamlForAi(yaml)
    expect(sanitized).not.toBeNull()
    expect(sanitized).not.toContain('DemoValue')
    expect(sanitized).not.toContain('env-secret')
    expect(sanitized).toContain('[REDACTED]')
  })

  it('redacts anchored and aliased command arrays and healthcheck strings', () => {
    const yaml = [
      'services:',
      '  redis:',
      '    image: redis:7',
      '    command: &redis_cmd',
      '      - redis-server',
      '      - --requirepass',
      '      - anchored-secret',
      '    healthcheck:',
      '      test:',
      '        - CMD-SHELL',
      '        - redis-cli --requirepass "health-secret" ping',
      '  cache:',
      '    image: redis:7',
      '    command: *redis_cmd',
    ].join('\n')
    const sanitized = sanitizeComposeYamlForAi(yaml)
    expect(sanitized).not.toBeNull()
    expect(sanitized).not.toContain('anchored-secret')
    expect(sanitized).not.toContain('health-secret')
    expect(sanitized).toContain('[REDACTED]')
  })

  it('redacts numeric scalar passwords in merged healthcheck commands', () => {
    const yaml = [
      'x-health: &health {test: [CMD, tool, --password, 123456]}',
      'services:',
      '  app:',
      '    image: alpine',
      '    healthcheck: {<<: *health}',
    ].join('\n')
    const sanitized = sanitizeComposeYamlForAi(yaml)
    expect(sanitized).not.toBeNull()
    expect(sanitized).not.toContain('123456')
    expect(sanitized).toContain('[REDACTED]')
  })

  it('redacts Redis CLI -a argv secrets and leading-punctuation passwords', () => {
    const yaml = [
      'services:',
      '  redis:',
      '    image: redis:7',
      '    command: [CMD, redis-cli, -a, 123456]',
      '  cache:',
      '    image: redis:7',
      '    command: [CMD, redis-cli, -a, DemoValue]',
      '    healthcheck:',
      '      test: ["CMD-SHELL", "redis-cli --requirepass ]DemoValue"]',
    ].join('\n')
    const sanitized = sanitizeComposeYamlForAi(yaml)
    expect(sanitized).not.toBeNull()
    expect(sanitized).not.toContain('123456')
    expect(sanitized).not.toContain('DemoValue')
    expect(sanitized).toContain('[REDACTED]')
  })

  it('returns a parse-error indicator instead of raw YAML on syntax errors', () => {
    const raw = 'services:\n  app:\n    image: [unclosed\n    environment:\n      - DB_PASSWORD=raw-unparsed-secret'
    expect(sanitizeComposeYamlForAi(raw)).toBeNull()
  })
})
