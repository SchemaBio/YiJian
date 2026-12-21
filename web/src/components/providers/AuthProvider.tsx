'use client';
import { BusinessPermissionContext } from './BusinessPermissionProvider';
import { userHasPermission, type BusinessPermission } from '@/lib/permissions';
import { getRuntimeBackendFlavor } from '@/lib/runtime-config';
import { useText } from '@/i18n/useText';
import { LocalizedError } from '@/i18n/errors';


import React, { createContext, useContext, useState, useEffect, useCallback, useRef } from 'react';
import type { User, UserOrganizationInfo, OrgRole } from '@/types/user';
import type { LoginResponse } from '@/types/auth';
import { SESSION_GENERATION_KEY, sessionGeneration } from '@/lib/api';
import { authApi } from '@/lib/auth';
import { STORAGE_KEYS } from '@/lib/storage';
import { hashPassword } from '@/lib/crypto';

const LOGOUT_PENDING_KEY = 'yijian:logout-pending';
const DEV_MOCK_AUTH = process.env.NODE_ENV !== 'production' && process.env.NEXT_PUBLIC_DEV_MOCK_AUTH === 'true';

const MOCK_USER: User = {
  id: 'dev-mock-user-001',
  email: 'dev@example.com',
  name: '开发者',
  systemRole: 'PLATFORM_ADMIN',
  orgId: 'dev-mock-org-001',
  isActive: true,
  approvalStatus: 'approved',
  createdAt: new Date().toISOString(),
  updatedAt: new Date().toISOString(),
};

const MOCK_ORG: UserOrganizationInfo = {
  id: 'dev-mock-org-001',
  name: '开发测试机构',
  slug: 'dev-lab',
  description: '本地开发环境',
  orgRole: 'PLATFORM_ADMIN',
  isActive: true,
};

interface AuthContextType {
  hasPermission: (permission: BusinessPermission) => boolean;
  refreshSession: () => Promise<void>;
  user: User | null;
  organizations: UserOrganizationInfo[];
  currentOrg: UserOrganizationInfo | null;
  isLoading: boolean;
  isAuthenticated: boolean;
  login: (email: string, password: string, remember?: boolean, activationCode?: string) => Promise<void>;
  resendActivation: (email: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
  updateProfile: (data: { name: string }) => Promise<User>;
  changePassword: (oldPassword: string, newPassword: string) => Promise<void>;
  deleteAccount: (email: string) => Promise<void>;
  switchOrganization: (orgId: string) => Promise<void>;
  hasOrgRole: (role: OrgRole) => boolean;
  hasAnyOrgRole: (...roles: OrgRole[]) => boolean;
  isPlatformAdmin: () => boolean;
  isSuperAdmin: () => boolean;
}

const AuthContext = createContext<AuthContextType | undefined>(undefined);

function clearStoredAuth() {
  localStorage.removeItem(STORAGE_KEYS.USER);
  localStorage.removeItem(STORAGE_KEYS.LEGACY_AUTH_TOKENS);
  localStorage.removeItem(STORAGE_KEYS.ORGANIZATIONS);
  localStorage.removeItem(STORAGE_KEYS.CURRENT_ORG);
  localStorage.removeItem(STORAGE_KEYS.ACTIVE_UPLOAD);
}

function persistDevAuthState(nextUser: User, nextOrgs: UserOrganizationInfo[], nextOrg: UserOrganizationInfo | null) {
  if (!DEV_MOCK_AUTH) {
    // Production sessions are cookie-backed and revalidated with the backend on
    // page load. Do not keep account/org profile data in localStorage.
    localStorage.removeItem(STORAGE_KEYS.USER);
    localStorage.removeItem(STORAGE_KEYS.ORGANIZATIONS);
    localStorage.removeItem(STORAGE_KEYS.CURRENT_ORG);
    return;
  }

  localStorage.setItem(STORAGE_KEYS.USER, JSON.stringify(nextUser));
  localStorage.setItem(STORAGE_KEYS.ORGANIZATIONS, JSON.stringify(nextOrgs));
  if (nextOrg) {
    localStorage.setItem(STORAGE_KEYS.CURRENT_ORG, JSON.stringify(nextOrg));
  } else {
    localStorage.removeItem(STORAGE_KEYS.CURRENT_ORG);
  }
}

/** Public auth pages: unauthenticated users belong here; never hard-reload them. */
const PUBLIC_AUTH_PATHS = ['/login', '/register', '/forgot-password', '/reset-password', '/privacy', '/agreement', '/service', '/terms', '/refund', '/verify-email'] as const;

function isPublicAuthPath(pathname: string): boolean {
  return PUBLIC_AUTH_PATHS.some(
    (path) => pathname === path || pathname.startsWith(`${path}/`)
  );
}

function loginRedirectForCurrentPath(): string {
  if (typeof window === 'undefined') return '/login';
  const { pathname, search } = window.location;
  // Already on an auth page — do not bounce to /login (avoids full-page reload loops).
  if (isPublicAuthPath(pathname)) {
    return `${pathname}${search}`;
  }
  const next = `${pathname}${search}`;
  if (!next || next === '/') return '/login';
  return `/login?next=${encodeURIComponent(next)}`;
}

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const t = useText();
  const [logoutState, setLogoutState] = useState<'idle' | 'pending' | 'failed'>('idle');
  const [user, setUser] = useState<User | null>(null);
  const [organizations, setOrganizations] = useState<UserOrganizationInfo[]>([]);
  const [currentOrg, setCurrentOrg] = useState<UserOrganizationInfo | null>(null);
  const [isLoading, setIsLoading] = useState(true);
  const sessionRevision = useRef(0);

  const applySession = useCallback((nextUser: User, nextOrg: UserOrganizationInfo | null) => {
    sessionRevision.current += 1;
    const nextOrgs = nextOrg ? [nextOrg] : [];
    setUser(nextUser);
    setOrganizations(nextOrgs);
    setCurrentOrg(nextOrg);
    persistDevAuthState(nextUser, nextOrgs, nextOrg);
  }, []);

  const resetSession = useCallback(() => {
    sessionRevision.current += 1;
    clearStoredAuth();
    setUser(null);
    setOrganizations([]);
    setCurrentOrg(null);
  }, []);

  // Validate the cookie-backed session with the backend before trusting stored UI state.
  useEffect(() => {
    let cancelled = false;

    const loadSession = async () => {
      if (localStorage.getItem(LOGOUT_PENDING_KEY) === sessionGeneration()) {
        setLogoutState('failed');
        setIsLoading(false);
        return;
      }
      localStorage.removeItem(LOGOUT_PENDING_KEY);
      if (DEV_MOCK_AUTH) {
        const storedUser = localStorage.getItem(STORAGE_KEYS.USER);
        if (storedUser) {
          try {
            const parsed = JSON.parse(storedUser) as User;
            applySession(parsed, MOCK_ORG);
          } catch {
            resetSession();
          }
        }
        setIsLoading(false);
        return;
      }

      try {
        // Probe auth first. /v1/orgs/me is not under /v1/auth/*, so a parallel
        // unauthenticated 401 would fire schema:auth-expired (refresh + hard
        // redirect). Only fetch org after we know the session is valid.
        const currentUser = await authApi.getCurrentUser();
        if (cancelled) return;
        const currentOrg = await authApi.getCurrentOrganization().catch(() => null);
        if (cancelled) return;
        applySession(
          currentUser,
          currentOrg ? { ...currentOrg, orgRole: currentUser.systemRole } : null
        );
      } catch {
        if (!cancelled) {
          resetSession();
        }
      } finally {
        if (!cancelled) {
          setIsLoading(false);
        }
      }
    };

    loadSession();
    const onSessionChanged = (event: StorageEvent) => {
      if (event.key === SESSION_GENERATION_KEY) window.location.reload();
      if (event.key === LOGOUT_PENDING_KEY && event.newValue === sessionGeneration()) setLogoutState('failed');
    };
    window.addEventListener('storage', onSessionChanged);
    return () => {
      window.removeEventListener('storage', onSessionChanged);
      cancelled = true;
    };
  }, [applySession, resetSession]);

  const login = useCallback(async (email: string, password: string, remember = false, activationCode?: string) => {
    setIsLoading(true);
    try {
      if (DEV_MOCK_AUTH) {
        applySession({ ...MOCK_USER, email }, MOCK_ORG);
        return;
      }
      const hashedPassword = await hashPassword(password, email);
      const response: LoginResponse = await authApi.login({
        email,
        password: hashedPassword,
        remember,
        ...(activationCode ? { activation_code: activationCode } : {}),
      });

      localStorage.removeItem(STORAGE_KEYS.LEGACY_AUTH_TOKENS);
      applySession(response.user, response.currentOrg ?? response.organizations[0] ?? null);
    } finally {
      setIsLoading(false);
    }
  }, [applySession]);

  const resendActivation = useCallback(async (email: string, password: string) => {
    if (DEV_MOCK_AUTH) {
      return;
    }
    const hashedPassword = await hashPassword(password, email);
    await authApi.resendActivation({ email, password: hashedPassword });
  }, []);

  const logout = useCallback(async () => {
    setLogoutState('pending');
    const generation = localStorage.getItem(LOGOUT_PENDING_KEY) ?? sessionGeneration();
    localStorage.setItem(LOGOUT_PENDING_KEY, generation);
    try {
      if (!DEV_MOCK_AUTH) await authApi.logout(generation);
    } catch {
      setLogoutState('failed');
      return;
    }
    localStorage.removeItem(LOGOUT_PENDING_KEY);
    resetSession();
    window.location.replace('/login');
  }, [resetSession]);

  const updateProfile = useCallback(async (data: { name: string }): Promise<User> => {
    if (!user) {
      throw new LocalizedError("interface.notAuthenticated0c91ac", undefined, "Not authenticated");
    }
    if (DEV_MOCK_AUTH) {
      const nextUser = { ...user, name: data.name, updatedAt: new Date().toISOString() };
      setUser(nextUser);
      persistDevAuthState(nextUser, organizations, currentOrg);
      return nextUser;
    }
    const nextUser = await authApi.updateProfile(data);
    setUser(nextUser);
    persistDevAuthState(nextUser, organizations, currentOrg);
    return nextUser;
  }, [currentOrg, organizations, user]);

  const deleteAccount = useCallback(async (email: string) => {
    if (!user) {
      throw new LocalizedError("interface.notAuthenticated0c91ac", undefined, "Not authenticated");
    }
    if (DEV_MOCK_AUTH) {
      resetSession();
      return;
    }
    await authApi.deleteAccount(email);
    resetSession();
  }, [resetSession, user]);

  const changePassword = useCallback(async (oldPassword: string, newPassword: string) => {
    if (!user) {
      throw new LocalizedError("interface.notAuthenticated0c91ac", undefined, "Not authenticated");
    }
    if (DEV_MOCK_AUTH) {
      return;
    }
    const [preparedOld, preparedNew] = await Promise.all([
      hashPassword(oldPassword, user.email),
      hashPassword(newPassword, user.email),
    ]);
    await authApi.changePassword({ old_password: preparedOld, new_password: preparedNew });
  }, [user]);

  const switchOrganization = useCallback(async (orgId: string) => {
    const org = organizations.find(o => o.id === orgId);
    if (org) {
      if (DEV_MOCK_AUTH) {
        localStorage.setItem(STORAGE_KEYS.CURRENT_ORG, JSON.stringify(org));
      }
      setCurrentOrg(org);
    }
  }, [organizations]);

  const hasOrgRole = useCallback((role: OrgRole): boolean => {
    return user?.systemRole === role || currentOrg?.orgRole === role;
  }, [currentOrg, user]);

  const hasAnyOrgRole = useCallback((...roles: OrgRole[]): boolean => {
    return roles.some((role) => user?.systemRole === role || currentOrg?.orgRole === role);
  }, [currentOrg, user]);

  const isPlatformAdmin = useCallback((): boolean => {
    return user?.systemRole === 'PLATFORM_ADMIN';
  }, [user]);

  const isSuperAdmin = isPlatformAdmin;
  const hasPermission = useCallback((permission: BusinessPermission) => userHasPermission(user, permission, getRuntimeBackendFlavor()), [user]);
  const userId = user?.id;
  const refreshSession = useCallback(async () => {
    if (!userId || DEV_MOCK_AUTH) return;
    const revision = ++sessionRevision.current;
    try {
      const nextUser = await authApi.getCurrentUser();
      if (revision !== sessionRevision.current) return;
      const nextOrg = getRuntimeBackendFlavor() === 'squid'
        ? await authApi.getCurrentOrganization().catch(() => null)
        : null;
      if (revision !== sessionRevision.current) return;
      if (nextOrg) {
        applySession(nextUser, { ...nextOrg, orgRole: nextUser.systemRole });
      } else {
        setUser(nextUser);
      }
    } catch {
      if (revision === sessionRevision.current) {
        setUser(previous => previous ? { ...previous, permissions: [] } : previous);
      }
    }
  }, [applySession, userId]);
  useEffect(() => {
    const refresh = () => { void refreshSession(); };
    window.addEventListener('focus', refresh);
    window.addEventListener('schema:permissions-changed', refresh);
    return () => { window.removeEventListener('focus', refresh); window.removeEventListener('schema:permissions-changed', refresh); };
  }, [refreshSession]);


  // Listen for auth-expired event from api.ts refresh failure.
  useEffect(() => {
    const handleAuthExpired = () => {
      resetSession();
      if (typeof window === 'undefined') return;
      // On public auth pages, clear local state only. Assigning location.href
      // to /login while already there causes a full reload → infinite loop when
      // session probes still get 401 (e.g. cold visit with no cookies).
      if (isPublicAuthPath(window.location.pathname)) return;
      window.location.href = loginRedirectForCurrentPath();
    };
    window.addEventListener('schema:auth-expired', handleAuthExpired);
    return () => window.removeEventListener('schema:auth-expired', handleAuthExpired);
  }, [resetSession]);

  const value: AuthContextType = {
    hasPermission, refreshSession,
    user,
    organizations,
    currentOrg,
    isLoading,
    isAuthenticated: !!user,
    login,
    resendActivation,
    logout,
    updateProfile,
    changePassword,
    deleteAccount,
    switchOrganization,
    hasOrgRole,
    hasAnyOrgRole,
    isPlatformAdmin,
    isSuperAdmin,
  };

  if (logoutState !== 'idle') {
    return <main className="mx-auto max-w-md space-y-4 p-8">
      <p role="status">{t(logoutState === 'pending' ? 'common.signingOut' : 'common.signOutUnconfirmed')}</p>
      {logoutState === 'failed' && <button className="underline" onClick={() => void logout()}>{t('common.signOut094774')}</button>}
    </main>;
  }
  return (
    <AuthContext.Provider value={value}>
      <BusinessPermissionContext.Provider value={hasPermission}>{children}</BusinessPermissionContext.Provider>
    </AuthContext.Provider>
  );
}

export function useAuth() {
  const context = useContext(AuthContext);
  if (context === undefined) {
    throw new Error('useAuth must be used within an AuthProvider');
  }
  return context;
}
