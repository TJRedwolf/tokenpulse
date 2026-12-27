const LINE_BREAK_RE = /[\r\n\u0085\u2028\u2029]+/g;
const UNSAFE_CONTROL_RE = /[\u0000-\u001f\u007f-\u009f\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069]/g;

function sanitizeSingleLineControlChars(value: string): string {
  return value.replace(LINE_BREAK_RE, ' ').replace(UNSAFE_CONTROL_RE, '');
}

export function escapeYamlDoubleQuoted(value: string): string {
  return value
    .replace(/\\/g, '\\\\')
    .replace(/"/g, '\\"')
    .replace(/\$/g, () => '$$')
    .replace(/\r/g, '\\r')
    .replace(/\n/g, '\\n')
    .replace(UNSAFE_CONTROL_RE, '');
}

export function quoteBashSingle(value: string): string {
  const sanitized = sanitizeSingleLineControlChars(value);
  return `'${sanitized.replace(/'/g, `'\\''`)}'`;
}

export function quotePowerShellSingle(value: string): string {
  const sanitized = sanitizeSingleLineControlChars(value);
  const escaped = sanitized.replace(/['\u2018\u2019\u201a\u201b]/g, (ch) => ch + ch);
  return `'${escaped}'`;
}
