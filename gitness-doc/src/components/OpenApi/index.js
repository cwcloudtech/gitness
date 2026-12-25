import {useEffect, useState} from 'react';

// The page of an API: the web component openapi-doc, with the address of static/config.js and the
// texts of the .mdx page.
export default function OpenApi({unavailable = 'The address of the API is not configured on this site.', labels}) {
  const [src, setSrc] = useState(null);

  // After the first rendering: the built page doesn't know the settings of the container, and
  // there are no web components on the server.
  useEffect(() => {
    const url = (window.GITNESS_DOC?.openapiUrl ?? '').trim();
    // A variable which was not replaced (pnpm start) is not a setting.
    import('./openapi-doc').then(() => setSrc(url.startsWith('$') ? '' : url));
  }, []);

  if (src === '') return <div className="alert alert--secondary">{unavailable}</div>;
  return src && <openapi-doc src={src} labels={JSON.stringify(labels)} />;
}
