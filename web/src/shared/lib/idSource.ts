let idSource: ((name: string) => string | undefined) | undefined

export function setIdSource(source?: (name: string) => string | undefined): void {
  idSource = source
}

export function drawId(name: string, draw: () => string): string {
  return idSource?.(name) ?? draw()
}
