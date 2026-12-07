import { useCallback } from 'react';

export function getApiUrl(path: string): string {
  const clean = path.replace(/^\/+/, '');
  return `/api/${clean}`;
}

export function useApiUrl() {
  const stableGetApiUrl = useCallback((path: string): string => {
    return getApiUrl(path);
  }, []);

  return { getApiUrl: stableGetApiUrl };
}
