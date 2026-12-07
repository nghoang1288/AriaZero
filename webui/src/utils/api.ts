export interface AuthMeResponse {
  authEnabled: boolean;
  authenticated: boolean;
  username: string;
}

export interface AppConfigResponse {
  version: string;
  features: {
    search: boolean;
  };
  jackettPublicUrl: string;
}

let unauthorizedHandler: (() => void) | null = null;

export function setUnauthorizedHandler(cb: (() => void) | null): void {
  unauthorizedHandler = cb;
}

export interface ApiFetchOptions extends RequestInit {
  skipAuthRedirect?: boolean;
}

export async function apiFetch(
  input: string,
  init: ApiFetchOptions = {},
): Promise<Response> {
  const { skipAuthRedirect, ...requestInit } = init;
  const response = await fetch(input, {
    ...requestInit,
    credentials: 'same-origin',
  });

  if (response.status === 401 && !skipAuthRedirect) {
    unauthorizedHandler?.();
  }

  return response;
}
