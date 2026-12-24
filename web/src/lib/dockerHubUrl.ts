export interface DockerHubUrlResolution {
  url: string;
  usesHostGateway: boolean;
}

export function isLoopbackHostname(hostname: string): boolean {
  const host = hostname.trim().toLowerCase().replace(/^\[|\]$/g, '').replace(/\.$/, '');
  if (host === 'localhost' || host === '::1' || host.endsWith('.localhost')) return true;
  const parts = host.split('.');
  return (
    parts.length === 4 &&
    parts[0] === '127' &&
    parts.every((part) => /^\d{1,3}$/.test(part) && Number(part) <= 255)
  );
}

export function resolveDockerHubUrl(origin: string): DockerHubUrlResolution {
  try {
    const parsed = new URL(origin);
    if (isLoopbackHostname(parsed.hostname)) {
      const port = parsed.port ? `:${parsed.port}` : '';
      return {
        url: `${parsed.protocol}//host.docker.internal${port}`,
        usesHostGateway: true,
      };
    }
    return { url: origin, usesHostGateway: false };
  } catch {
    return { url: origin, usesHostGateway: false };
  }
}
