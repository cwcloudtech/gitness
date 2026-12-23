import {useEffect, useState} from 'react';

// The contact form of cwcloud-website: POST /v1/contactreq of the API of CWCloud. The address of
// the API and the id of the form come from static/config.js, the texts from the .mdx page.

const empty = {firstname: '', name: '', email: '', subject: '', message: ''};
const isEmail = (value) => /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(value);

export default function CWCloudContactForm({
  endpointPath = '/v1/contactreq',
  firstNameLabel = 'First name',
  nameLabel = 'Name',
  emailLabel = 'Email',
  subjectLabel = 'Subject',
  messageLabel = 'Message',
  sendButtonLabel = 'Send',
  sendingLabel = 'Sending…',
  successLabel = 'Message sent',
  failureLabel = 'The message could not be sent',
  rateLimitLabel = 'You have just sent a message: wait a little before the next one',
  invalidEmailLabel = 'Invalid email',
  requiredFieldsLabel = 'Required fields missing',
  unavailable = 'The contact form is not configured on this site.',
}) {
  const [config, setConfig] = useState(null);
  const [form, setForm] = useState(empty);
  const [state, setState] = useState({});

  // After the first rendering: the built page doesn't know the settings of the container.
  useEffect(() => {
    // A variable which was not replaced (pnpm start) is not a setting.
    const read = (value = '') => (value.startsWith('$') ? '' : value.trim());
    const c = window.GITNESS_DOC ?? {};
    setConfig({apiUrl: read(c.apiUrl).replace(/\/+$/, ''), id: read(c.contactFormId)});
  }, []);

  if (config && !(config.apiUrl && config.id)) {
    return <div className="alert alert--secondary">{unavailable}</div>;
  }

  const submit = async (event) => {
    event.preventDefault();
    const values = Object.fromEntries(Object.entries(form).map(([key, value]) => [key, value.trim()]));
    const missing = Object.entries({email: emailLabel, subject: subjectLabel, message: messageLabel})
      .filter(([key]) => !values[key])
      .map(([, label]) => label);
    if (missing.length) return setState({error: `${requiredFieldsLabel}: ${missing.join(', ')}`});
    if (!isEmail(values.email)) return setState({error: invalidEmailLabel});

    setState({sending: true});
    try {
      const res = await fetch(config.apiUrl + endpointPath, {
        method: 'POST',
        headers: {'Content-Type': 'application/json'},
        body: JSON.stringify({id: config.id, ...values}),
      });
      if (res.ok) {
        setForm({...form, message: ''});
        return setState({sent: true});
      }
      const answer = await res.json().catch(() => ({}));
      const reason = answer.i18n_code === 'cf_rate_limiting' ? rateLimitLabel : [failureLabel, answer.error].filter(Boolean).join(': ');
      setState({error: answer.cid ? `${reason}, CID: ${answer.cid}` : reason});
    } catch {
      setState({error: failureLabel});
    }
  };

  const field = (key, label, props = {}, Tag = 'input') => (
    <label>
      <span>{label}{props.required && <b aria-hidden="true"> *</b>}</span>
      <Tag name={key} value={form[key]} onChange={(e) => setForm({...form, [key]: e.target.value})} {...props} />
    </label>
  );

  return (
    <form className="contact" onSubmit={submit} noValidate>
      <div className="contact__row">
        {field('firstname', firstNameLabel, {autoComplete: 'given-name'})}
        {field('name', nameLabel, {autoComplete: 'family-name'})}
      </div>
      {field('email', emailLabel, {type: 'email', autoComplete: 'email', required: true})}
      {field('subject', subjectLabel, {required: true})}
      {field('message', messageLabel, {rows: 6, required: true}, 'textarea')}
      {state.sent && <div className="alert alert--success" role="status">{successLabel}</div>}
      {state.error && <div className="alert alert--danger" role="alert">{state.error}</div>}
      <button type="submit" className="button button--primary" disabled={!config || state.sending}>
        {state.sending ? sendingLabel : sendButtonLabel}
      </button>
    </form>
  );
}
