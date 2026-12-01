import { Link } from '@tanstack/react-router';
import { ExternalLink } from 'lucide-react';
import { useT } from '../../i18n/useT.ts';
import { may } from '../../lib/roles.ts';
import { buttonClass } from '../../ui/buttonStyles.ts';
import { Card } from '../../ui/table.tsx';

const LINK = 'text-foreground underline underline-offset-2';

/**
 * ApiTab points to the API explorer the manager serves at /api/explorer
 * (backlog 1.8): a link that opens it in a new tab rather than a frame, so
 * the explorer keeps its policy that forbids framing (backlog 1.29;
 * ruling R1 of plan 2026-12-01-developer-area-2.153). Both it and the
 * API description answer an MFA-complete session only, like the shell.
 */
export function ApiTab({ org, role }: { org: string; role: string | undefined }) {
  const t = useT();
  const a = t.developer.api;
  return (
    <>
      <Card className="gap-3 p-5">
        <h2 className="text-[15px] font-semibold">{a.explorerTitle}</h2>
        <p className="text-[13px] text-muted-foreground">{a.explorerText}</p>
        <div className="flex flex-wrap items-center gap-4">
          <a href="/api/explorer" target="_blank" rel="noopener noreferrer" className={buttonClass('primary')}>
            <ExternalLink size={14} aria-hidden="true" />
            {a.openExplorer}
            <span className="sr-only"> {t.shell.opensInNewTab}</span>
          </a>
          <a href="/api/openapi.json" target="_blank" rel="noopener noreferrer" className={`text-[13px] ${LINK}`}>
            {a.description}
            <span className="sr-only"> {t.shell.opensInNewTab}</span>
          </a>
        </div>
      </Card>
      <Card className="gap-2 p-5">
        <h2 className="text-[15px] font-semibold">{a.tokensTitle}</h2>
        <p className="text-[13px] text-muted-foreground">{a.tokensText}</p>
        <ul className="ml-4 list-disc text-[13px]">
          <li>
            <Link to="/account/tokens" className={LINK}>
              {a.personalTokens}
            </Link>
          </li>
          <li>
            {may(role, 'tokens.manage') ? (
              <Link to="/o/$org/settings/tokens" params={{ org }} className={LINK}>
                {a.orgTokens}
              </Link>
            ) : (
              a.orgTokensAdmin
            )}
          </li>
        </ul>
      </Card>
    </>
  );
}
