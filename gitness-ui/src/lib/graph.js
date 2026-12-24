/**
 * The columns of a pipeline by dependency: a job comes after all those it needs. Without `needs`, it waits
 * for the stage before its own. Gives {columns: [[job]], links: [[from, to]]}, a link being two names.
 */
export const byNeeds = (stages) => {
  const jobs = new Map();
  stages.forEach((s, i) => s.jobs.forEach((job) => jobs.set(job.name, { job, needs: job.needs ? job.needs : (stages[i - 1]?.jobs || []).map((j) => j.name) })));
  const depths = new Map();
  const depth = (name) => {
    if (depths.has(name)) return depths.get(name);
    depths.set(name, 0); // A loop can't go on.
    const d = Math.max(-1, ...jobs.get(name).needs.filter((n) => jobs.has(n)).map(depth)) + 1;
    depths.set(name, d);
    return d;
  };
  const columns = [];
  const links = [];
  for (const [name, { job, needs }] of jobs) {
    (columns[depth(name)] ||= []).push(job);
    if (job.needs) needs.filter((n) => jobs.has(n)).forEach((n) => links.push([n, name]));
  }
  return { columns, links };
};

/** The name which the jobs of a matrix or of `parallel` share: "api: [go, linux]" and "test 1/3" give "api" and "test". */
export const groupName = (name) => name.replace(/([\s:]+(\[.*\]|\d+[\s:/\\]+\d+))+\s*$/, "") || name;

/** The jobs of a column, those of a same stage and of a same group together: [{key, name, jobs}]. Alone, a job keeps its whole name. */
export const groups = (jobs) => {
  const all = new Map();
  for (const j of jobs) {
    const key = JSON.stringify([j.stage, groupName(j.name)]);
    if (!all.has(key)) all.set(key, []);
    all.get(key).push(j);
  }
  return [...all].map(([key, list]) => (list.length > 1 ? { key, name: groupName(list[0].name), jobs: list } : { key: list[0].name, name: list[0].name, jobs: list }));
};
