// <openapi-doc src="https://api.example.com/openapi.json"></openapi-doc>
//
// A web component which shows an OpenAPI 3 document: its sections, its endpoints, their
// parameters, their payloads and a curl command. It has no dependency.
//
// Attributes: src, and labels, a JSON object which replaces some of the texts below.
// Colours and fonts: the page's ones, and the --openapi-* variables. It follows color-scheme.
// The address of the page keeps the open endpoint: #get-v1-projects-id

const texts = {
  loading: 'Loading the documentation of the API…',
  failure: 'The documentation of the API could not be read:',
  search: 'Filter by section or endpoint',
  none: 'No endpoint has these words.',
  endpoints: 'Endpoints:',
  document: 'OpenAPI document',
  parameters: 'Parameters',
  body: 'Body',
  responses: 'Answers',
  example: 'Example',
  copy: 'Copy',
  copied: 'Copied',
  link: 'Link to this endpoint',
  required: 'required',
  nullable: 'may be null',
  deprecated: 'deprecated',
  fields: 'Fields',
  values: 'Values:',
  default: 'Default:',
  such: 'Example:',
};

const css = `
:host {
  --accent: var(--openapi-accent, light-dark(#0b57d0, #8ab4f8));
  --muted: var(--openapi-muted, light-dark(#5a5a66, #b4b4c0));
  --border: var(--openapi-border, light-dark(#e2e2e8, #3a3a44));
  --soft: var(--openapi-soft, light-dark(#f6f6f8, #222228));
  --page: var(--openapi-background, light-dark(#fff, #18181c));
  --mono: var(--openapi-mono, ui-monospace, SFMono-Regular, Menlo, Consolas, monospace);
  display: block;
  line-height: 1.5;
}
* { box-sizing: border-box; }
p { margin: 0 0 .75rem; }
a { color: var(--accent); }
code, pre, .path { font-family: var(--mono); font-size: .85em; }
p code, td code { padding: .1em .35em; background: var(--soft); border: 1px solid var(--border); border-radius: 5px; }
small, .muted { color: var(--muted); }
:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.search { position: sticky; top: var(--openapi-top, 0); z-index: 1; display: flex; flex-wrap: wrap; align-items: center; gap: .5rem 1rem; padding: .75rem 0; background: var(--page); }
.search input { flex: 1 1 16rem; min-width: 0; padding: .6rem .9rem; font: inherit; color: inherit; background: var(--soft); border: 1px solid var(--border); border-radius: 8px; }
summary { cursor: pointer; list-style: none; }
summary::-webkit-details-marker { display: none; }
summary::before { content: ""; flex: none; width: .45em; height: .45em; margin: 0 .15em; border: solid var(--muted); border-width: 0 2px 2px 0; transform: rotate(-45deg); transition: transform .15s; }
[open] > summary::before { transform: rotate(45deg); }
.section { border-bottom: 1px solid var(--border); }
.section > summary { display: flex; align-items: center; gap: .6rem; padding: .8rem .25rem; }
.section > summary:hover h2 { color: var(--accent); }
h2 { margin: 0; font-size: 1.1rem; }
h3 { margin: 1.25rem 0 .5rem; font-size: .95rem; }
.section > div { padding-bottom: 1rem; }
.operation { margin-bottom: .5rem; border: 1px solid var(--border); border-radius: 8px; scroll-margin-top: calc(var(--openapi-top, 0px) + 5rem); }
.operation[open] { border-color: var(--accent); }
.operation > summary { display: grid; grid-template-columns: auto 4.2rem minmax(0, 1fr); align-items: center; gap: .2rem .6rem; padding: .55rem .75rem; border-radius: 8px; }
.operation > summary:hover { background: var(--soft); }
.path { overflow-wrap: anywhere; font-weight: 600; }
.about { grid-column: 3; font-size: .88rem; color: var(--muted); }
.operation > div { padding: 0 .75rem .9rem; border-top: 1px solid var(--border); }
.method { color: var(--tone); background: color-mix(in srgb, var(--tone) 13%, transparent); padding: .1rem .3rem; border-radius: 5px; font: 700 .72rem/1.5 var(--mono); text-align: center; text-transform: uppercase; }
.method { --tone: light-dark(#5a5a66, #b4b4c0); }
.method.get, .method.head { --tone: light-dark(#1257a8, #8ab8f5); }
.method.post { --tone: light-dark(#17663a, #7fd3a0); }
.method.put, .method.patch { --tone: light-dark(#874a00, #f0b86a); }
.method.delete { --tone: light-dark(#b3261e, #ff9d94); }
.scroll { overflow-x: auto; }
table { width: 100%; border-collapse: collapse; font-size: .88rem; }
td { padding: .45rem .6rem .45rem 0; vertical-align: top; border-top: 1px solid var(--border); }
tr:first-child > td { border-top: 0; }
td:first-child { width: 32%; min-width: 9rem; }
td p { margin: 0; overflow-wrap: anywhere; }
.name { font-family: var(--mono); font-size: .85rem; font-weight: 600; overflow-wrap: anywhere; }
.type { font-family: var(--mono); font-size: .78rem; color: var(--muted); overflow-wrap: anywhere; }
.need { color: light-dark(#b3261e, #ff9d94); font-size: .78rem; }
.more > summary, .answer > summary { display: flex; flex-wrap: wrap; align-items: center; gap: .5rem; padding: .3rem 0; font-size: .88rem; }
.more > div, .answer > div { margin-left: .4rem; padding-left: .9rem; border-left: 2px solid var(--border); }
.status { font: 700 .82rem var(--mono); }
.code { position: relative; }
pre { margin: 0; padding: .8rem 5.5rem .8rem .9rem; overflow-x: auto; background: var(--soft); border: 1px solid var(--border); border-radius: 8px; }
button { font: inherit; font-size: .78rem; color: inherit; background: var(--page); border: 1px solid var(--border); border-radius: 6px; padding: .2rem .55rem; cursor: pointer; }
button:hover { border-color: var(--accent); color: var(--accent); }
.code button { position: absolute; top: .5rem; right: .5rem; }
.link { float: right; margin: .6rem 0 0 1rem; }
.link + p { margin-top: .9rem; }
.error { padding: 1rem; border: 1px solid light-dark(#b3261e, #ff9d94); border-radius: 8px; }
@media (max-width: 600px) {
  .operation > summary { grid-template-columns: auto minmax(0, 1fr); }
  .method { justify-self: start; min-width: 4.2rem; }
  .path, .about { grid-column: 1 / -1; }
}
@media (prefers-reduced-motion: reduce) { * { transition: none !important; } }
`;

/** An element. The texts of the document are only ever added as text, never as HTML. */
function h(tag, props, ...children) {
  const el = Object.assign(document.createElement(tag), props);
  el.append(...children.flat().filter((x) => x || x === 0));
  return el;
}

/** A <details> whose content(el) is only made when it opens: a schema may contain itself. */
function fold(className, summary, content, open) {
  const body = h('div');
  const el = h('details', {className}, h('summary', {}, summary), body);
  const fill = () => {
    if (el.open && !body.childNodes.length) body.append(...[content(el)].flat().filter(Boolean));
  };
  el.addEventListener('toggle', fill);
  el.unfold = () => { el.open = true; fill(); };
  if (open) el.unfold();
  return el;
}

/** Paragraphs, with their `code`. */
const prose = (text = '') => text.split(/\n{2,}/).filter(Boolean).map((p) => h('p', {}, p.split(/(`[^`]+`)/).map((x) => (/^`.+`$/.test(x) ? h('code', {}, x.slice(1, -1)) : x))));

const slug = (text) => text.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
const methods = ['get', 'post', 'put', 'patch', 'delete', 'head', 'options', 'trace'];
const quote = (text) => `'${text.replaceAll("'", `'\\''`)}'`;

/**
 * Whether a text has a word. One of one or two letters is only looked for at the beginning of the
 * others: "ai" finds the AI section, not the emails.
 */
const has = (text, word) => (word.length > 2 ? text.includes(word) : text.split(/[^\p{L}\p{N}]+/u).some((w) => w.startsWith(word)));

class OpenapiDoc extends HTMLElement {
  static observedAttributes = ['src', 'labels'];

  constructor() {
    super();
    this.attachShadow({mode: 'open'});
    this.follow = () => this.show(true);
  }

  connectedCallback() {
    window.addEventListener('hashchange', this.follow);
    this.load();
  }

  disconnectedCallback() {
    window.removeEventListener('hashchange', this.follow);
    this.stop?.abort();
  }

  attributeChangedCallback(name, before, now) {
    if (this.isConnected && this.stop && before !== now) this.load();
  }

  async load() {
    this.stop?.abort();
    const {signal} = (this.stop = new AbortController());
    this.t = {...texts};
    try {
      Object.assign(this.t, JSON.parse(this.getAttribute('labels') || '{}'));
    } catch {
      // The texts in English
    }
    this.src = new URL(this.getAttribute('src') || '', document.baseURI).href;
    this.draw(h('p', {role: 'status'}, this.t.loading));
    try {
      const res = await fetch(this.src, {signal});
      if (!res.ok) throw new Error(res.status);
      this.doc = await res.json();
      this.read();
      if (!signal.aborted) this.render();
    } catch (err) {
      if (signal.aborted) return;
      console.error('openapi-doc:', err);
      this.draw(h('p', {className: 'error', role: 'alert'}, `${this.t.failure} `, h('a', {href: this.src}, this.src)));
    }
  }

  draw(...content) {
    this.shadowRoot.replaceChildren(h('style', {textContent: css}), ...content);
  }

  /** The endpoints by section, in the order of the document. */
  read() {
    const sections = new Map((this.doc.tags || []).map((x) => [x.name, {name: x.name, about: x.description, operations: []}]));
    const ids = new Set();
    for (const [path, item] of Object.entries(this.doc.paths)) {
      for (const method of methods.filter((m) => item[m])) {
        const op = item[method];
        const known = new Set((op.parameters || []).map((p) => this.follows(p)).map((p) => `${p.in} ${p.name}`));
        const shared = (item.parameters || []).map((p) => this.follows(p)).filter((p) => !known.has(`${p.in} ${p.name}`));
        const parameters = [...shared, ...(op.parameters || []).map((p) => this.follows(p))];
        for (const name of op.tags?.length ? op.tags : ['API']) {
          if (!sections.has(name)) sections.set(name, {name, operations: []});
          let id = slug(`${method}-${path}`);
          while (ids.has(id)) id += '-2';
          ids.add(id);
          sections.get(name).operations.push({...op, id, method, path, parameters, text: `${name} ${method} ${path} ${op.summary || ''}`.toLowerCase()});
        }
      }
    }
    this.sections = [...sections.values()].filter((s) => s.operations.length);
  }

  render() {
    const {t, doc, sections} = this;
    const count = h('small', {role: 'status'});
    const list = h('div');
    const input = h('input', {type: 'search', placeholder: t.search, ariaLabel: t.search, spellcheck: false});
    const fill = () => {
      const words = input.value.toLowerCase().split(/\s+/).filter(Boolean);
      const found = sections.map((s) => ({...s, operations: s.operations.filter((o) => words.every((w) => has(o.text, w)))})).filter((s) => s.operations.length);
      count.textContent = `${t.endpoints} ${found.reduce((n, s) => n + s.operations.length, 0)}`;
      this.shown = found.map((s) => {
        const el = fold('section', [h('h2', {}, s.name), h('small', {}, s.operations.length)], (section) => {
          section.operations = new Map(s.operations.map((o) => [o.id, this.operation(o)]));
          return [...prose(s.about), ...section.operations.values()];
        }, words.length > 0);
        el.ids = new Set(s.operations.map((o) => o.id));
        return el;
      });
      list.replaceChildren(...(found.length ? this.shown : [h('p', {}, t.none)]));
    };
    let timer;
    input.addEventListener('input', () => {
      clearTimeout(timer);
      timer = setTimeout(fill, 120);
    });
    this.clear = () => {
      input.value = '';
      fill();
    };
    fill();
    this.draw(
      ...prose(doc.info?.description),
      h('p', {}, h('small', {}, `${doc.info?.title || 'API'} ${doc.info?.version || ''} · `, h('a', {href: this.src}, t.document))),
      h('div', {className: 'search', role: 'search'}, input, count),
      list,
    );
    this.show(false);
  }

  /** Opens the endpoint of the address of the page. */
  show(clear) {
    const id = decodeURIComponent(window.location.hash.slice(1));
    if (!id || !this.shown) return;
    let section = this.shown.find((s) => s.ids.has(id));
    if (!section && clear && this.sections.some((s) => s.operations.some((o) => o.id === id))) {
      this.clear();
      section = this.shown.find((s) => s.ids.has(id));
    }
    if (!section) return;
    section.unfold();
    const operation = section.operations.get(id);
    operation.unfold();
    operation.scrollIntoView();
  }

  operation(o) {
    const {t} = this;
    return fold('operation', [
      h('span', {className: `method ${o.method}`}, o.method),
      h('span', {className: 'path'}, o.path.split(/(?=\/)/).flatMap((x) => [x, h('wbr')])),
      h('span', {className: 'about'}, o.deprecated && h('span', {className: 'need'}, `${t.deprecated} `), o.summary),
    ], () => {
      const body = this.follows(o.requestBody);
      return [
        h('a', {className: 'link', href: `#${o.id}`, title: t.link, ariaLabel: t.link}, '#'),
        ...prose(o.description),
        o.parameters.length > 0 && [h('h3', {}, t.parameters), this.rows(o.parameters.map((p) => ({name: p.name, where: p.in, required: p.required, schema: {...this.follows(p.schema), description: p.description, example: p.example ?? p.schema?.example}, type: this.type(p.schema)})))],
        body && [h('h3', {}, t.body), ...this.content(body.content)],
        h('h3', {}, t.example),
        this.command(o, body),
        h('h3', {}, t.responses),
        ...Object.keys(o.responses || {}).sort().map((status) => this.answer(status, this.follows(o.responses[status]), status[0] === '2')),
      ].flat();
    });
  }

  answer(status, response, open) {
    const tone = {2: 'post', 3: 'get', 4: 'put', 5: 'delete'}[status[0]] || '';
    const title = [h('span', {className: `status method ${tone}`}, status), h('span', {}, response.description)];
    if (!Object.keys(response.content || {}).length) return h('p', {className: 'answer'}, title[0], ' ', title[1]);
    return fold('answer', title, () => this.content(response.content), open);
  }

  /** The schemas of a payload, by type of content. */
  content(content = {}) {
    return Object.entries(content).flatMap(([type, {schema}]) => [
      h('p', {}, h('span', {className: 'type'}, [type, this.type(schema)].filter(Boolean).join(' · '))),
      this.schema(schema),
    ]);
  }

  /** The object that a $ref names. */
  follows(x, depth = 0) {
    if (!x?.$ref || depth > 20) return x;
    const at = x.$ref.startsWith('#/') ? x.$ref.slice(2).split('/').reduce((o, k) => o?.[decodeURIComponent(k).replaceAll('~1', '/').replaceAll('~0', '~')], this.doc) : null;
    const {$ref, ...own} = x;
    return {...this.follows(at || {}, depth + 1), ...own};
  }

  /** A schema with the ones that it extends. */
  whole(schema, depth = 0) {
    const s = this.follows(schema) || {};
    if (!s.allOf || depth > 20) return s;
    const {allOf, ...own} = s;
    return [...allOf.map((x) => this.whole(x, depth + 1)), own].reduce((a, b) => ({
      ...a, ...b, properties: {...a.properties, ...b.properties}, required: [...(a.required || []), ...(b.required || [])],
    }), {});
  }

  type(schema, depth = 0) {
    if (!schema || depth > 5) return '';
    if (schema.$ref) return schema.$ref.split('/').pop();
    const several = schema.oneOf || schema.anyOf || (schema.allOf?.length === 1 && schema.allOf);
    if (several) return several.map((x) => this.type(x, depth + 1)).join(' | ');
    if (schema.items) return `${this.type(schema.items, depth + 1) || 'any'}[]`;
    const kind = [schema.type ?? (schema.properties || schema.allOf ? 'object' : 'any')].flat().join(' | ');
    return schema.format ? `${kind} (${schema.format})` : kind;
  }

  schema(schema) {
    const s = this.whole(schema);
    if (s.items) return this.schema(s.items);
    const properties = Object.entries(s.properties || {});
    if (properties.length) return this.rows(properties.map(([name, x]) => ({name, schema: this.whole(x), type: this.type(x), required: s.required?.includes(name)})));
    const variants = s.oneOf || s.anyOf;
    if (variants) return h('div', {}, variants.map((x) => fold('more', this.type(x), () => this.schema(x))));
    return h('div', {}, this.details(s));
  }

  rows(list) {
    const {t} = this;
    return h('div', {className: 'scroll'}, h('table', {}, h('tbody', {}, list.map(({name, where, type, required, schema}) => h('tr', {},
      h('td', {},
        h('div', {className: 'name'}, name),
        h('div', {className: 'type'}, [type, where].filter(Boolean).join(' · ')),
        required && h('div', {className: 'need'}, t.required)),
      h('td', {}, this.details(schema), this.nested(schema) && fold('more', t.fields, () => this.schema(schema))),
    )))));
  }

  /** Whether a field has fields of its own. */
  nested(schema) {
    let s = this.whole(schema);
    for (let i = 0; s.items && i < 5; i++) s = this.whole(s.items);
    return Object.keys(s.properties || {}).length > 0 || !!(s.oneOf || s.anyOf);
  }

  details(s) {
    const {t} = this;
    const text = (x) => (typeof x === 'string' ? x : JSON.stringify(x));
    const values = s.enum || this.follows(s.items)?.enum;
    return [
      ...prose(s.description),
      values && h('p', {}, `${t.values} `, values.flatMap((v) => [h('code', {}, text(v)), ' '])),
      s.default !== undefined && h('p', {}, `${t.default} `, h('code', {}, text(s.default))),
      s.example !== undefined && s.example !== null && h('p', {className: 'muted'}, `${t.such} `, h('code', {}, text(s.example))),
      s.nullable && h('p', {className: 'muted'}, t.nullable),
    ].filter(Boolean);
  }

  /** A value for a schema: its example, or its required fields. */
  sample(schema, depth = 0) {
    const s = this.whole(schema);
    if (s.example !== undefined) return s.example;
    if (s.default !== undefined) return s.default;
    if (s.enum) return s.enum[0];
    if (depth > 4) return null;
    if (s.oneOf || s.anyOf) return this.sample((s.oneOf || s.anyOf)[0], depth + 1);
    if (s.items) return [this.sample(s.items, depth + 1)];
    if (s.properties) {
      const names = Object.keys(s.properties);
      const kept = names.filter((n) => s.required?.includes(n));
      return Object.fromEntries((kept.length ? kept : names.slice(0, 2)).map((n) => [n, this.sample(s.properties[n], depth + 1)]));
    }
    return {integer: 1, number: 1, boolean: true, string: '…', object: {}}[[s.type].flat()[0]] ?? '…';
  }

  command(o, body) {
    const {doc, t} = this;
    const server = new URL((doc.servers?.[0]?.url || '/').replace(/\{(\w+)\}/g, (all, name) => doc.servers[0].variables?.[name]?.default ?? all), this.src).href.replace(/\/$/, '');
    const query = o.parameters.filter((p) => p.in === 'query' && p.required).map((p) => `${p.name}=<${p.name}>`).join('&');
    const lines = [`curl${o.method === 'get' ? '' : ` -X ${o.method.toUpperCase()}`} ${quote(server + o.path.replace(/\{([^}]+)\}/g, '<$1>') + (query && `?${query}`))}`];
    const name = Object.keys((o.security || doc.security || [])[0] || {})[0];
    const scheme = this.follows(doc.components?.securitySchemes?.[name]);
    if (scheme?.type === 'apiKey' && scheme.in === 'header') lines.push(`-H ${quote(`${scheme.name}: <token>`)}`);
    else if (scheme?.type === 'http') lines.push(scheme.scheme === 'basic' ? "-u '<user>:<password>'" : "-H 'Authorization: Bearer <token>'");
    else if (scheme) lines.push("-H 'Authorization: Bearer <token>'");
    const [type, media] = Object.entries(body?.content || {})[0] || [];
    if (type === 'multipart/form-data') {
      const s = this.whole(media.schema);
      for (const [field, x] of Object.entries(s.properties || {})) {
        if (this.whole(x).format === 'binary') lines.push(`-F ${quote(`${field}=@<file>`)}`);
        else if (s.required?.includes(field)) lines.push(`-F ${quote(`${field}=${this.sample(x)}`)}`);
      }
    } else if (type) {
      lines.push(`-H ${quote(`Content-Type: ${type}`)}`, `-d ${quote(JSON.stringify(media.example ?? this.sample(media.schema), null, 2))}`);
    }
    const text = lines.join(' \\\n  ');
    const copy = h('button', {type: 'button'}, t.copy);
    copy.addEventListener('click', async () => {
      await navigator.clipboard.writeText(text);
      copy.textContent = t.copied;
      setTimeout(() => { copy.textContent = t.copy; }, 1500);
    });
    return h('div', {className: 'code'}, h('pre', {tabIndex: 0}, h('code', {}, text)), copy);
  }
}

if (!customElements.get('openapi-doc')) customElements.define('openapi-doc', OpenapiDoc);
