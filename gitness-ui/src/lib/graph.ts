/** A job, as far as the graph needs. */
export interface Step {
  name: string;
  stage?: string;
  needs?: string[] | null;
}
export interface JobGroup<J> {
  key: string;
  name: string;
  jobs: J[];
}

/**
 * The columns of a pipeline by dependency: a job comes after all those it needs. Without `needs`, it waits
 * for the stage before its own. Gives {columns: [[job]], links: [[from, to]]}, a link being two names.
 */
export const byNeeds = <J extends Step>(stages: { jobs: J[] }[]) => {
  const jobs = new Map<string, { job: J; needs: string[] }>();
  stages.forEach((s, i) => s.jobs.forEach((job) => jobs.set(job.name, { job, needs: job.needs ? job.needs : (stages[i - 1]?.jobs || []).map((j) => j.name) })));
  const depths = new Map<string, number>();
  const depth = (name: string): number => {
    const known = depths.get(name);
    if (known !== undefined) return known;
    depths.set(name, 0); // A loop can't go on.
    const d = Math.max(-1, ...jobs.get(name)!.needs.filter((n) => jobs.has(n)).map(depth)) + 1;
    depths.set(name, d);
    return d;
  };
  const columns: J[][] = [];
  const links: [string, string][] = [];
  for (const [name, { job, needs }] of jobs) {
    (columns[depth(name)] ||= []).push(job);
    if (job.needs) needs.filter((n) => jobs.has(n)).forEach((n) => links.push([n, name]));
  }
  return { columns, links };
};

/** The name which the jobs of a matrix or of `parallel` share: "api: [go, linux]" and "test 1/3" give "api" and "test". */
export const groupName = (name: string) => name.replace(/([\s:]+(\[.*\]|\d+[\s:/\\]+\d+))+\s*$/, "") || name;

/** The jobs of a column, those of a same stage and of a same group together: [{key, name, jobs}]. Alone, a job keeps its whole name. */
export const groups = <J extends Step>(jobs: J[]): JobGroup<J>[] => {
  const all = new Map<string, J[]>();
  for (const j of jobs) {
    const key = JSON.stringify([j.stage, groupName(j.name)]);
    if (!all.has(key)) all.set(key, []);
    all.get(key)!.push(j);
  }
  return [...all].map(([key, list]) => (list.length > 1 ? { key, name: groupName(list[0].name), jobs: list } : { key: list[0].name, name: list[0].name, jobs: list }));
};
