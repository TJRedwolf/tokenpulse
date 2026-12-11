export function escapeYamlDoubleQuoted(value: string): string {
  return value
    .replace(/\\/g, '\\\\')
    .replace(/"/g, '\\"')
    .replace(/\$/g, () => '$$')
    .replace(/\r/g, '\\r')
    .replace(/\n/g, '\\n');
}

export function quoteBashSingle(value: string): string {
  const sanitized = value.replace(/[\r\n\0]+/g, ' ');
  return `'${sanitized.replace(/'/g, `'\\''`)}'`;
}

export function quotePowerShellSingle(value: string): string {
  const sanitized = value
    .replace(/[\r\n]+/g, ' ')
    .replace(/[\u0000-\u001f\u007f]/g, '');
  const escaped = sanitized.replace(/['\u2018\u2019\u201a\u201b]/g, (ch) => ch + ch);
  return `'${escaped}'`;
}
