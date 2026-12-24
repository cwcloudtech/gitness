import Head from '@docusaurus/Head';
import useBaseUrl from '@docusaurus/useBaseUrl';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';

// Tells the search engines what Gitness is, on the home page (https://schema.org).
export default function StructuredData() {
  const {siteConfig, i18n} = useDocusaurusContext();
  const home = `${siteConfig.url}/`;
  const publisher = {'@type': 'Organization', '@id': `${home}#publisher`, name: 'CWCloud', url: 'https://www.cwcloud.tech'};
  const graph = [
    publisher,
    {
      '@type': 'WebSite',
      '@id': `${home}#website`,
      name: 'Gitness',
      url: useBaseUrl('/', {absolute: true}),
      inLanguage: i18n.currentLocale,
      publisher: {'@id': publisher['@id']},
    },
    {
      '@type': 'SoftwareApplication',
      '@id': `${home}#software`,
      name: 'Gitness',
      url: home,
      image: `${home}img/og-image.png`,
      applicationCategory: 'DeveloperApplication',
      operatingSystem: 'Linux, Docker, Kubernetes',
      license: 'https://opensource.org/license/mit',
      isAccessibleForFree: true,
      offers: {'@type': 'Offer', price: '0', priceCurrency: 'EUR'},
      sameAs: ['https://gitness.cwcloud.tech/oss/gitness'],
      publisher: {'@id': publisher['@id']},
    },
  ];
  return (
    <Head>
      <script type="application/ld+json">{JSON.stringify({'@context': 'https://schema.org', '@graph': graph})}</script>
    </Head>
  );
}
