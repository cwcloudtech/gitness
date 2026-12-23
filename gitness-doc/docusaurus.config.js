import {themes} from 'prism-react-renderer';

// The address of the site is only known when the container starts: the Dockerfile turns this
// one into ${GITNESS_DOC_URL}, which envsubst replaces.
const url = 'https://gitness-doc.invalid';
const description = 'Documentation of gitness, a lighter, open source remake of GitLab CE';

/** @type {import('@docusaurus/types').Config} */
export default {
  title: 'gitness',
  tagline: description,
  favicon: 'img/favicon.ico',
  url,
  baseUrl: '/',
  trailingSlash: false,
  onBrokenLinks: 'throw',
  onBrokenAnchors: 'throw',
  // The .md files are plain Markdown, only the .mdx ones have components.
  markdown: {format: 'detect', hooks: {onBrokenMarkdownLinks: 'throw', onBrokenMarkdownImages: 'throw'}},
  // The settings of the container
  scripts: ['/config.js'],

  i18n: {
    defaultLocale: 'en',
    locales: ['en', 'fr'],
    localeConfigs: {en: {label: 'English'}, fr: {label: 'Français'}},
  },

  plugins: [
    [
      '@easyops-cn/docusaurus-search-local',
      {
        hashed: true,
        language: ['en', 'fr'],
        docsRouteBasePath: '/docs',
        indexPages: true,
        indexBlog: false,
        highlightSearchTermsOnTargetPage: true,
        removeDefaultStopWordFilter: true,
        removeDefaultStemmer: true,
      },
    ],
  ],

  presets: [
    [
      'classic',
      /** @type {import('@docusaurus/preset-classic').Options} */
      ({
        docs: {routeBasePath: 'docs', sidebarPath: './sidebars.js'},
        blog: false,
        theme: {customCss: './src/css/custom.css'},
      }),
    ],
  ],

  themeConfig:
    /** @type {import('@docusaurus/preset-classic').ThemeConfig} */
    ({
      image: 'img/og-image.png',
      metadata: [
        {name: 'description', content: description},
        {name: 'keywords', content: 'gitness, git, gitlab, ci/cd, runner, self-hosted'},
      ],
      colorMode: {respectPrefersColorScheme: true},
      navbar: {
        logo: {alt: 'gitness', src: 'img/logo.svg', width: 86, height: 46},
        items: [
          {type: 'doc', docId: 'README', label: 'Documentation', position: 'left'},
          {type: 'doc', docId: 'contact', label: 'Contact', position: 'left'},
          {type: 'localeDropdown', position: 'right'},
        ],
      },
      footer: {
        logo: {alt: 'CWCloud', src: 'img/cwcloud.png', srcDark: 'img/cwcloud-dark.png', href: 'https://www.cwcloud.tech', width: 140},
        copyright: 'gitness is a product of <a href="https://www.cwcloud.tech" target="_blank" rel="noopener">cwcloud.tech</a>',
      },
      prism: {theme: themes.github, darkTheme: themes.dracula, additionalLanguages: ['bash', 'json', 'ini', 'nginx']},
    }),
};
