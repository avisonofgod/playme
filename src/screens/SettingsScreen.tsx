import { useEffect, useState } from 'react';
import { type Settings } from '../api/client';
import type { AppContext } from '../App';

function compactEnabled(settings: Settings): boolean {
  return settings.compact_mode === true || settings.compact_mode === 'true';
}

export default function SettingsScreen({ ctx }: { ctx: AppContext }) {
  const [settings, setSettings] = useState<Settings>({});
  const [raw, setRaw] = useState('{}');
  const [err, setErr] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const [savingCompact, setSavingCompact] = useState(false);

  useEffect(() => {
    setSettings(ctx.settings);
    setRaw(JSON.stringify(ctx.settings, null, 2));
  }, [ctx.settings]);

  async function saveCompact(enabled: boolean) {
    if (savingCompact) return;
    setSavingCompact(true);
    setErr(null);
    setSaved(false);
    try {
      const updated = await ctx.updateSettings({ compact_mode: enabled });
      setSettings(updated);
      setRaw(JSON.stringify(updated, null, 2));
      setSaved(true);
    } catch (e) {
      setErr(String(e));
    } finally {
      setSavingCompact(false);
    }
  }

  async function save(e: React.FormEvent) {
    e.preventDefault();
    setErr(null); setSaved(false);
    try {
      const parsed = JSON.parse(raw) as Settings;
      const updated = await ctx.updateSettings(parsed);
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

      <label className="setting-toggle">
        <input
          type="checkbox"
          aria-label="Modo compacto"
          checked={compactEnabled(settings)}
          disabled={savingCompact}
          onChange={e => void saveCompact(e.target.checked)}
        />
        <span className="toggle-visual" aria-hidden="true" />
        <span className="setting-toggle-text">
          <strong>Modo compacto</strong>
          <small>Reduce paddings, miniaturas y controles en las listas de pistas.</small>
        </span>
      </label>

      <form onSubmit={save} className="settings-form">
        <label>Configuración (JSON)</label>
        <textarea value={raw} onChange={e => setRaw(e.target.value)} rows={20} spellCheck={false} />
        <button type="submit">Guardar</button>
      </form>
      <pre className="settings-preview">{JSON.stringify(settings, null, 2)}</pre>
    </section>
  );
}
