import {themes} from 'prism-react-renderer';

// The address of the site is only known when the container starts: nginx/30-gitness-doc.sh
// replaces this one with GITNESS_DOC_URL.
const url = 'https://gitness-doc.invalid';
const description = 'Documentation of gitness, a lighter, open source remake of GitLab CE';

// The search and the tags only repeat the other pages. nginx/default.conf asks the search engines
// not to index them either.
const notIndexed = ['/search', '/docs/tags', '/docs/tags/**', '/fr/search', '/fr/docs/tags', '/fr/docs/tags/**'];

// /sitemap.xml lists the pages of every language, each with its translations: they have the same
// addresses, after /fr.
async function createSitemapItems({defaultCreateSitemapItems, ...params}) {
  const items = await defaultCreateSitemapItems(params);
  return items.flatMap((item) => {
    const en = item.url.replace(`${url}/fr`, url);
    const fr = en.replace(url, `${url}/fr`);
    const links = [{lang: 'en', url: en}, {lang: 'fr', url: fr}, {lang: 'x-default', url: en}];
    return (params.siteConfig.baseUrl === '/' ? [en, fr] : [fr]).map((page) => ({...item, url: page, links}));
  });
}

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
  markdown: {format: 'detect', mermaid: true, hooks: {onBrokenMarkdownLinks: 'throw', onBrokenMarkdownImages: 'throw'}},
  // The settings of the container
  scripts: ['/config.js'],

  i18n: {
    defaultLocale: 'en',
    locales: ['en', 'fr'],
    localeConfigs: {en: {label: 'English'}, fr: {label: 'Français'}},
  },

  themes: ['@docusaurus/theme-mermaid'],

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
        sitemap: {changefreq: null, priority: null, ignorePatterns: notIndexed, createSitemapItems},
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
        {property: 'og:site_name', content: 'Gitness'},
        {property: 'og:type', content: 'website'},
        {property: 'og:image:width', content: '1200'},
        {property: 'og:image:height', content: '630'},
        {property: 'og:image:alt', content: 'Gitness, a lighter GitLab in Go and React'},
      ],
      colorMode: {respectPrefersColorScheme: true},
      // The icons are CSS masks, by className (src/css/custom.css, "Navbar").
      navbar: {
        logo: {alt: 'gitness', src: 'img/logo.svg', width: 86, height: 46},
        items: [
          {to: '/docs', activeBaseRegex: '/docs(?!/contact)', label: 'Documentation', position: 'left', className: 'cwc-nav-ic cwc-nav-ic-docs'},
          {to: '/open-letter', label: 'Open letter', position: 'left', className: 'cwc-nav-ic cwc-nav-ic-letter'},
          {to: '/docs/contact', label: 'Contact', position: 'left', className: 'cwc-nav-ic cwc-nav-ic-contact'},
          {type: 'localeDropdown', position: 'right'},
          {label: 'Sources', href: 'https://gitness.cwcloud.tech/oss/gitness', position: 'right', className: 'cwc-nav-ic cwc-nav-ic-sources cwc-nav-cta'},
        ],
      },
      footer: {
        logo: {alt: 'CWCloud', src: 'img/cwcloud.png', srcDark: 'img/cwcloud-dark.png', href: 'https://www.cwcloud.tech', width: 140},
        copyright: 'gitness is a product of <a href="https://www.cwcloud.tech" target="_blank" rel="noopener">cwcloud.tech</a>',
      },
      prism: {theme: themes.github, darkTheme: themes.dracula, additionalLanguages: ['bash', 'json', 'ini', 'nginx']},
    }),
};
