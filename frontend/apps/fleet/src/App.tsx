// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState, useSyncExternalStore } from 'react';
import { ArrowRight, ChevronRight, Globe, LockKeyhole, Moon, Network, Sun } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import {
  Link, Outlet, useLocation, useMatches, useNavigate, useNavigation, useParams, type RouteObject,
} from 'react-router-dom';
import { locales, setLocale } from './i18n/config';
import { browserSession, type ProviderSession, segment } from './provider';
import { inventoryRoutes } from './inventory';
import { usageRoutes } from './usage';
import { tenantRoutes } from './tenants';
import type { AdoptionPlan, Instance, Placement } from './contract.generated';
import { Button } from './components/ui/button';
import { HiddenField, TextField } from './components/ui/fields';
import { Select } from './components/ui/select';

export function routes(session: ProviderSession): RouteObject[] {
  const signedIn = Boolean(session.identityToken() || session.binding);
  return [{
    element: <Shell session={session} />,
    children: signedIn ? [
      { index: true, element: <ProjectPicker /> },
      ...inventoryRoutes(session),
      ...usageRoutes(session),
      ...tenantRoutes(session),
      { path: '*', element: <ProjectPicker /> },
    ] : [{ path: '*', element: <SignedOut external={session.external} error={session.error} issuerError={session.issuerError} /> }],
  }];
}

function Preferences() {
  const { t, i18n } = useTranslation();
  const language = i18n.resolvedLanguage === 'zh' ? 'zh-CN' : i18n.resolvedLanguage ?? 'en';
  const [dark, setDark] = useState(() => window.matchMedia?.('(prefers-color-scheme: dark)').matches ?? false);
  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
  }, [dark]);
  return (
    <div className="ml-auto flex items-center gap-2">
      <div className="flex items-center gap-1">
        <Globe size={16} aria-hidden />
        <Select compact label={t('language')} value={language} onValueChange={setLocale}
          options={Object.entries(locales).map(([value, label]) => ({ value, label }))} />
      </div>
      <Button variant="icon" aria-label={t(dark ? 'light' : 'dark')}
        onClick={() => setDark(!dark)}>
        {dark ? <Sun size={18} /> : <Moon size={18} />}
      </Button>
    </div>
  );
}

const noSubscription = () => () => {};

// The project's sections: the name in the path row, and the link that opens it from another one.
const sections = {
  instances: ['instances', 'usage.toInstances'], tenants: ['tenants.title', 'tenants.open'], usage: ['usage.title', 'usage.open'],
} as const;
type Section = keyof typeof sections;

function Shell({ session }: { session: ProviderSession }) {
  const { t } = useTranslation();
  const { project, id } = useParams();
  const loaded = useMatches().at(-1)?.loaderData as { instance?: Instance; plan?: AdoptionPlan; placement?: Placement } | undefined;
  const name = (loaded?.instance ?? loaded?.plan)?.binding.instanceName || loaded?.placement?.name || loaded?.placement?.token || id;
  const navigation = useNavigation();
  const home = `/projects/${encodeURIComponent(project ?? '')}/`;
  const { pathname } = useLocation();
  const section: Section = pathname.startsWith(home + 'usage') ? 'usage' :
    pathname.startsWith(home + 'tenants') || pathname.startsWith(home + 'reserve') ? 'tenants' : 'instances';
  const expiryError: ProviderSession['error'] = 'unauthorized';
  const error = useSyncExternalStore(session.subscribe ?? noSubscription, () => session.error);
  const [expired, setExpired] = useState(false);
  useEffect(() => {
    if (!session.expires) return;
    const timer = window.setTimeout(() => {
      session.refuse?.('unauthorized');
      setExpired(true);
    }, Math.max(0, session.expires - Date.now()));
    return () => window.clearTimeout(timer);
  }, [session]);
  // Recheck open reviews without issuing a new plan or accepting anything.
  useEffect(() => {
    if (!session.binding || error || expired) return;
    let active = true;
    const refresh = async () => {
      if (document.visibilityState !== 'visible') return;
      const current = await browserSession(null);
      if (!active) return;
      if (current.error === 'unavailable') session.refuse?.('unavailable');
      else if (current.binding !== session.binding) session.refuse?.('unauthorized');
    };
    const timer = window.setInterval(refresh, 30_000);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      active = false;
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [session, error, expired]);
  return (
    <div className="flex min-h-dvh flex-col">
      <header className="border-b">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-2 px-5 py-3 sm:gap-4">
          <Link to="/" className="flex items-center gap-2 font-semibold tracking-tight">
            <img src="/favicon.svg" alt="" className="size-9" />
            DeviceChain
            <span className="hidden border-l pl-4 text-sm font-medium text-muted-foreground sm:inline">{t('title')}</span>
          </Link>
          <Preferences />
          {session.subject && !expired && (
            <span className="max-w-48 text-sm wrap-anywhere">{session.subject}</span>
          )}
          {session.binding && !expired && (
            <form method="post" action="/auth/logout">
              <Button type="submit" variant="outline">{t('signOut')}</Button>
            </form>
          )}
        </div>
      </header>
      <main className="app-gradient flex-1">
        <div className="mx-auto max-w-6xl space-y-6 px-5 py-8">
          {project && !expired && !error && (session.binding || session.identityToken()) && (
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <nav className="flex flex-wrap items-center gap-2 wrap-anywhere">
                <Link className="link" to="/">{t('projects')}</Link>
                <ChevronRight size={14} />
                <Link className="link" to={home + 'instances'}>{project}</Link>
                <ChevronRight size={14} />
                {section === 'tenants' ? <Link className="link" to={home + section}>{t(sections[section][0])}</Link> : t(sections[section][0])}
                {id && <><ChevronRight size={14} />{name}</>}
              </nav>
              <div className="ml-auto flex flex-wrap gap-x-4 gap-y-2 whitespace-nowrap">
                {(Object.keys(sections) as Section[]).filter(other => other !== section).map(other => (
                  <Link key={other} className="link" to={home + other}>{t(sections[other][1])}</Link>
                ))}
              </div>
            </div>
          )}
          {expired || error === 'unauthorized' ? <SignedOut external={session.external} error={expiryError} /> :
            error === 'unavailable' ? (
              <section className="panel space-y-4 p-6">
                <p role="alert">{t('error.unavailable')}</p>
                <Button onClick={() => window.location.reload()}>{t('retry')}</Button>
              </section>
            ) :
            navigation.state === 'loading' ? <p role="status">{t('loading')}</p> : <Outlet />}
        </div>
      </main>
    </div>
  );
}

function SignedOut({ error, external, issuerError }: Pick<ProviderSession, 'error' | 'external' | 'issuerError'>) {
  const { pathname } = useLocation();
  const { t } = useTranslation();
  return (
    <section className="panel mx-auto mt-[12vh] grid max-w-3xl overflow-hidden sm:grid-cols-[3fr_2fr]">
      <div className="space-y-4 p-8 sm:py-14 sm:pl-12">
        <div className="flex items-center gap-2 text-sm font-medium text-muted-foreground">
          <LockKeyhole size={16} />{t('title')}
        </div>
        <h1>{t('signedOut')}</h1>
        {error && <p role="alert" className="text-destructive">{issuerError ? t('error.issuer', { code: issuerError }) : t('error.' + error)}</p>}
        <p className="leading-relaxed text-muted-foreground">{t('access')}</p>
        <form method="post" action="/auth/login/builtin">
          <HiddenField name="returnTo" value={pathname} />
          <Button type="submit">{t('signIn')}<ArrowRight size={16} /></Button>
        </form>
        {external && (
          <form method="post" action="/auth/login/external">
            <HiddenField name="returnTo" value={pathname} />
            <Button type="submit" variant="outline">{t('signInExternal')}<ArrowRight size={16} /></Button>
          </form>
        )}
      </div>
      <div className="relative hidden items-center justify-center bg-primary/5 sm:flex" aria-hidden>
        <div className="grid-art absolute inset-0" />
        <div className="relative rounded-3xl border border-primary/25 bg-card p-6 text-primary shadow-lg shadow-primary/10">
          <Network size={64} strokeWidth={1.4} />
        </div>
      </div>
    </section>
  );
}

function ProjectPicker() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [invalid, setInvalid] = useState(false);
  return (
    <section className="panel mx-auto mt-[10vh] max-w-md space-y-5 p-8">
      <h1>{t('selectProject')}</h1>
      <form className="space-y-5" onSubmit={event => {
        event.preventDefault();
        const project = String(new FormData(event.currentTarget).get('project')).trim();
        try {
          void navigate('/projects/' + segment(project) + '/instances');
        } catch {
          setInvalid(true);
        }
      }}>
        <label>{t('projectId')}
          <TextField name="project" required aria-invalid={invalid} onInvalid={event => {
            event.preventDefault();
            event.currentTarget.focus();
            setInvalid(true);
          }} />
        </label>
        {invalid && <p role="alert">{t('error.invalidId')}</p>}
        <Button type="submit">{t('open')}<ArrowRight size={16} /></Button>
      </form>
    </section>
  );
}
