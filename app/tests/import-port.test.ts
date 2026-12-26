import { describe, expect, it } from 'vitest';
import { effectiveWsPort, resolveMobileImportPort, resolveMobileImportPorts } from '@/api';

describe('网络双端口解析（gRPC 端口 + WS 网关端口）', () => {
  it('旧包缺 wsPort 时按约定推导：9443 → 9444，其余 gRPC+1', () => {
    expect(resolveMobileImportPorts({ port: 9443 })).toEqual({ port: 9443, wsPort: 9444 });
    expect(resolveMobileImportPorts({ port: 8443 })).toEqual({ port: 8443, wsPort: 8444 });
    expect(resolveMobileImportPort({ port: 9443 })).toBe(9444);
  });

  it('新版导出包同时携带两个端口时原样沿用', () => {
    expect(resolveMobileImportPorts({ port: 9443, wsPort: 19444 })).toEqual({ port: 9443, wsPort: 19444 });
    expect(resolveMobileImportPorts({ port: 19443, wsPort: 19444 })).toEqual({ port: 19443, wsPort: 19444 });
    expect(effectiveWsPort({ port: 9443, wsPort: 9444 })).toBe(9444);
  });
});
