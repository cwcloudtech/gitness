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
