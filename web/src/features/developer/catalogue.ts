/** One area's tools, in the catalogue's order. */
export interface AreaGroup<T> {
  area: string;
  tools: T[];
}

/** groupByArea groups the catalogue's tools by the area that unlocks
 * them: areas in the order they first appear (the server lists tools in
 * the registry's order), tools in their own order within an area. */
export function groupByArea<T extends { area: string }>(tools: readonly T[]): AreaGroup<T>[] {
  const groups = new Map<string, T[]>();
  for (const tool of tools) {
    const list = groups.get(tool.area);
    if (list) list.push(tool);
    else groups.set(tool.area, [tool]);
  }
  return [...groups].map(([area, list]) => ({ area, tools: list }));
}
