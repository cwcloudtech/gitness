import {useEffect, useState} from 'react';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';

// The banner of cwmerch.eu: the choice is kept a year, in the same "CookieConsent" cookie.
const COOKIE = 'CookieConsent';
const texts = {
  fr: {text: 'Ce site web utilise des cookies pour assurer la meilleure expérience utilisateur possible.', more: 'En savoir plus', accept: 'Je comprends', terms: 'https://www.cwcloud.tech/fr/docs/saas/eu/terms'},
  en: {text: 'This website uses cookies to ensure you get the best experience.', more: 'Learn more', accept: 'I understand', terms: 'https://www.cwcloud.tech/docs/saas/eu/terms'},
};

export default function CookieBanner() {
  const {i18n} = useDocusaurusContext();
  const t = texts[i18n.currentLocale] || texts.en;
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    setVisible(!document.cookie.split('; ').some((c) => c.startsWith(`${COOKIE}=`)));
  }, []);
  if (!visible) return null;
  const accept = () => {
    document.cookie = `${COOKIE}=true; max-age=${365 * 24 * 3600}; path=/; SameSite=Lax${window.location.protocol === 'https:' ? '; Secure' : ''}`;
    setVisible(false);
  };
  return (
    <div className="cwc-cookies" role="region" aria-label="Cookies">
      <div className="cwc-cookies-content">
        <span className="cwc-cookies-icon" aria-hidden="true">
          <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M12 2a10 10 0 1 0 10 10 4 4 0 0 1-5-5 4 4 0 0 1-5-5" />
            <path d="M8.5 8.5v.01M16 15.5v.01M12 12v.01M11 17v.01M7 14v.01" />
          </svg>
        </span>
        <p className="cwc-cookies-text">{t.text} <a href={t.terms}>{t.more}</a></p>
      </div>
      <div className="cwc-cookies-actions">
        <button type="button" className="cwc-cookies-button" onClick={accept}>{t.accept}</button>
      </div>
    </div>
  );
}
