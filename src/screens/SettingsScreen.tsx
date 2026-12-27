import { useEffect, useState } from 'react';
import { api, type Settings } from '../api/client';
import type { AppContext } from '../App';

export default function SettingsScreen(_: { ctx: AppContext }) {
  const [settings, setSettings] = useState<Settings>({});
  const [raw, setRaw] = useState('{}');
  const [err, setErr] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    api.settings().then(s => { setSettings(s); setRaw(JSON.stringify(s, null, 2)); }).catch(e => setErr(String(e)));
  }, []);

  async function save(e: React.FormEvent) {
    e.preventDefault();
    setErr(null); setSaved(false);
    try {
      const parsed = JSON.parse(raw) as Settings;
      const updated = await api.updateSettings(parsed);
      setSettings(updated || parsed);
      setRaw(JSON.stringify(updated || parsed, null, 2));
      setSaved(true);
    } catch (e) { setErr(String(e)); }
  }

  return (
    <section className="screen">
      <h1>Ajustes</h1>
      {err && <div className="error-banner">{err}</div>}
      {saved && <div className="success-banner">Guardado</div>}
      <form onSubmit={save} className="settings-form">
        <label>Configuración (JSON)</label>
        <textarea value={raw} onChange={e => setRaw(e.target.value)} rows={20} spellCheck={false} />
        <button type="submit">Guardar</button>
      </form>
      <pre className="settings-preview">{JSON.stringify(settings, null, 2)}</pre>
    </section>
  );
}
