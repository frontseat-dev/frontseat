declare const __GREETING__: string;

export function greet(name: string): string {
  return `${__GREETING__} ${name}`;
}
