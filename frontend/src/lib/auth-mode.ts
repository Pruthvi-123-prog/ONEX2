const authDisabledEnv = import.meta.env.VITE_AUTH_DISABLED;

export const isAuthDisabledByDefault = authDisabledEnv !== 'false';
