// The labels of the categories are translated in i18n/fr/docusaurus-plugin-content-docs/current.json
const category = (label, ...items) => ({type: 'category', label, collapsed: false, items});

export default {
  doc: [
    'README',
    category('Install and run', 'installation', 'migrate-from-gitlab', 'synchronize', 'configuration', 'sign-in', 'identity-provider', 'emails', 'infrastructure', 'appearance', 'scaling', 'observability', 'audit', 'backup'),
    category('Use', 'shortcuts', 'web-ide', 'epics', 'ci-cd', 'runners', 'registry', 'pages', 'cli', 'api', 'rest-api', 'ai', 'skills'),
    category('Tutorials', 'move-from-gitlab-com', 'git', 'scion', 'bump-rules', 'mirror-rules', 'vault'),
    'differences-with-gitlab',
    'benchmark',
    'contact',
  ],
};
