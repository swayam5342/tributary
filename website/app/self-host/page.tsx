import type { Metadata } from "next";
import Link from "next/link";

import { CodeTabs } from "@/components/code-tabs";
import { DocsShell, type DocGroup } from "@/components/docs-shell";
import { GITHUB } from "@/components/site";

export const metadata: Metadata = {
  title: "Self-host",
  description: "Run Tributary on your own machine with Docker.",
};

const GROUPS: DocGroup[] = [
  {
    title: "Install",
    items: [
      ["need", "What you need"],
      ["start", "Start it"],
      ["google", "Connect Google"],
      ["https", "Use it from other devices"],
    ],
  },
  {
    title: "Run it",
    items: [
      ["encrypt", "Encrypted folders"],
      ["copies", "Second copies"],
      ["split", "Splitting large files"],
      ["checks", "File checks"],
      ["alerts", "Alerts"],
      ["admin", "Admin commands"],
      ["update", "Update and back up"],
    ],
  },
];

const COMPOSE_URL = "https://raw.githubusercontent.com/swayam5342/tributary/main/website/public/docker-compose.yml";

const DOWNLOAD = [
  { label: "Shell", code: `mkdir tributary && cd tributary\ncurl -fsSLO ${COMPOSE_URL}` },
  { label: "PowerShell", code: `mkdir tributary; cd tributary\niwr ${COMPOSE_URL} -OutFile docker-compose.yml` },
];

const ENV = [
  {
    label: "Shell",
    code: `cat > .env <<EOF
PUBLIC_URL=http://127.0.0.1:3000
POSTGRES_PASSWORD=$(openssl rand -hex 24)
ENCRYPTION_KEYS=k1:$(openssl rand -base64 32)
GOOGLE_CLIENT_ID=
GOOGLE_CLIENT_SECRET=
EOF`,
  },
  {
    label: "PowerShell",
    code: `$rng = [Security.Cryptography.RandomNumberGenerator]::Create()
$password, $key = [byte[]]::new(24), [byte[]]::new(32)
$rng.GetBytes($password); $rng.GetBytes($key)
@"
PUBLIC_URL=http://127.0.0.1:3000
POSTGRES_PASSWORD=$(-join ($password | % { $_.ToString("x2") }))
ENCRYPTION_KEYS=k1:$([Convert]::ToBase64String($key))
GOOGLE_CLIENT_ID=
GOOGLE_CLIENT_SECRET=
"@ | Set-Content .env`,
  },
];

const COMMANDS = [
  ["version", "Which release this is"],
  ["status", "Accounts, usage and when each background job last ran"],
  ["users", "List the accounts on this server"],
  ["create-user", "Add someone"],
  ["reset-password", "Set a new password, which they'll have to replace"],
  ["reset-2fa", "Turn off two-factor sign-in for someone who lost their phone"],
  ["delete-user", "Remove an account. Their files stay in their Drive"],
  ["transfer-admin", "Hand the admin role to someone else"],
  ["sync", "Check every linked account against Drive now"],
  ["links", "List the public Google links on this server"],
  ["upload-limit", "Show or change the largest upload allowed"],
];

export default function SelfHost() {
  return (
    <DocsShell current="/self-host" title="Self-hosting" lead="Run Tributary on your own machine with Docker. Your files stay in your Google accounts." groups={GROUPS} next={{ href: "/api-guide", label: "API guide" }}>
    <section>
      <h2 id="need">What you need</h2>
      <ul className="plain">
        <li>A machine with Docker and Docker Compose. The images are built for amd64 and arm64.</li>
        <li>A Google account to create a free Google Cloud project, which is what lets Tributary reach Drive.</li>
        <li>If you want to use it from other devices, a domain name and HTTPS.</li>
      </ul>
    </section>

    <section>
      <h2 id="start">Start it</h2>
      <p>
        Make a folder and download <code>docker-compose.yml</code> into it. It runs the app, its database and a daily backup of the
        database, and you can <a href={COMPOSE_URL}>read it first</a>.
      </p>
      <CodeTabs samples={DOWNLOAD} />
      <p>Create a <code>.env</code> file beside it, with its own random secrets:</p>
      <CodeTabs samples={ENV} />
      <p>
        Keep a copy of <code>ENCRYPTION_KEYS</code> somewhere safe. Without it, every linked account has to be set up again, and files in encrypted folders can never be read.
      </p>
      <p>Start it:</p>
      <CodeTabs samples={[{ label: "Shell", code: "docker compose up -d" }]} />
      <p>
        Open <a href="http://127.0.0.1:3000">http://127.0.0.1:3000</a>. The first account you create becomes the admin, and after that
        only the admin can add people.
      </p>
    </section>

    <section>
      <h2 id="google">Connect Google</h2>
      <p>Tributary uses your own Google project, so nothing passes through anyone else's. In the Google Cloud console:</p>
      <ol className="steps">
        <li>Create a project and enable the <b>Google Drive API</b>.</li>
        <li>On the consent screen, add the <code>drive.file</code> scope.</li>
        <li>Create an OAuth client of type <b>Web application</b>.</li>
        <li>Add these redirect addresses, using your <code>PUBLIC_URL</code>:</li>
      </ol>
      <CodeTabs samples={[{ label: "Redirect addresses", code: "http://127.0.0.1:3000/api/v1/auth/google/callback\nhttp://127.0.0.1:3000/api/v1/storage/google/callback" }]} />
      <p>
        Put the client ID and secret in <code>.env</code>, then run <code>docker compose up -d</code> again. You can now link accounts on
        the Storage page.
      </p>
      <p>
        While the consent screen is in <b>Testing</b>, every account you link has to be listed as a test user, and its sign-in expires
        after 7 days.
      </p>
    </section>

    <section>
      <h2 id="https">Use it from other devices</h2>
      <p>
        Sign-in cookies only work over HTTPS, apart from on <code>127.0.0.1</code>, so a plain address on your network won't keep you signed
        in. Put a reverse proxy such as Caddy or nginx in front of port 3000, then set <code>PUBLIC_URL</code> to the address people use,
        such as <code>https://files.example.com</code>, and update Google's redirect addresses to match. If the proxy
        speaks HTTP/2, up to 12 uploads can run at once instead of 4, with at most 3 going to each account.
      </p>
      <p>
        The compose file already trusts a proxy on the same machine, so the rate limits and the audit log see your visitors' real addresses.
        If your proxy runs somewhere else, add <code>TRUSTED_PROXIES</code> to <code>.env</code> with its address or range.
      </p>
      <p>
        Over HTTPS, a phone can install Tributary from the browser's menu. It then opens like an app, even without a connection, and on
        Android it shows up when you share files from another app.
      </p>
    </section>

    <section>
      <h2 id="encrypt">Encrypted folders</h2>
      <p>
        Choose <strong>Encrypt new files</strong> from a folder's menu, and new files in it and the folders inside are encrypted before they
        reach Google. Files already there stay as they are. Google can't read what's encrypted, but your server can, because it holds the key.
      </p>
      <p>
        Viewing, downloads, zips, moves and API keys all keep working. Names stay visible in Drive, and encrypted files have no thumbnails or
        Google links. Each file's key is sealed with <code>ENCRYPTION_KEYS</code>, so back that up before you use this: if it's lost, so are
        these files, even with a backup of the database.
      </p>
    </section>

    <section>
      <h2 id="copies">Second copies</h2>
      <p>
        Each file lives whole in one account, so losing that account loses the file. Choose <strong>Keep a copy in another account</strong>{" "}
        from a file's or folder's menu, and Tributary copies it to a different linked account in the background and checks the copy. It needs
        at least two accounts, and the copy uses space in the other one.
      </p>
      <p>
        If the first account fails or loses the file, it's read from the copy, and removing an account keeps every file that has one. If the
        database is ever lost, a sync puts copies back with their files. A copy whose file isn't in any linked account waits a day, to give you
        time to link the rest, then comes back as a file of its own.
      </p>
    </section>

    <section>
      <h2 id="split">Splitting large files</h2>
      <p>
        Free space adds up across accounts, but a file has to fit in one of them. Turn on <strong>splitting</strong> in Server settings, and a
        file too big for any one account is stored in parts across several instead. Files that fit in one account are never split.
      </p>
      <p>
        A split file has no thumbnail or Google link. Keep a copy of it and each part is copied to an account other than its own, so losing
        any one account loses nothing. Without a copy, it needs every account it's in, and removing one that has a part removes it from
        Tributary, though its other parts stay in Drive. If the database is ever lost, a sync puts it back together once it has seen every
        part.
      </p>
    </section>

    <section>
      <h2 id="checks">File checks</h2>
      <p>
        A sync notices files that go missing or change in Drive, at no cost. File checks go further, reading files back to confirm the bytes
        are intact, which uses your download allowance. By default a check reads up to 200 MB every 6 hours. Change both in Server settings,
        or turn it off. Files bigger than the limit aren't checked.
      </p>
      <p>Anything found shows on the Storage page, and in a banner on the other pages.</p>
    </section>

    <section>
      <h2 id="alerts">Alerts</h2>
      <p>
        Each person can have alerts sent to ntfy, Discord, a Telegram bot or any address that takes JSON, from <strong>Account</strong>. They say when an
        account can't be reached or is nearly full, when files go missing, change or are damaged, and when an API key is about to expire.
      </p>
      <p>
        They can also arrive as notifications on a phone or computer, from <strong>Notify this device</strong> on the same page. That needs
        HTTPS, or <code>127.0.0.1</code> on the computer itself, and on an iPhone, Tributary added to the Home Screen first. Notifications go
        through the browser's own push service, encrypted so only that device can read them, and need nothing set up on your server.
      </p>
      <p>
        Your server refuses to send to private, loopback and other local addresses, checked after the name is looked up, so an alert
        address can't be pointed at things on its own network. It doesn't know your firewall, though: a service with a public address
        that only your network can reach isn't caught. To use a ntfy of your own, add <code>ALERT_ALLOWED_HOSTS</code> to{" "}
        <code>.env</code> with its host name, address or range, separated by commas, then run <code>docker compose up -d</code> again
        so the server sees it. Those can use <code>http://</code> too.
      </p>
    </section>

    <section>
      <h2 id="admin">Admin commands</h2>
      <p>Run these on the server, from the folder with your compose file:</p>
      <CodeTabs samples={[{ label: "Shell", code: "docker compose exec api /tributary-cli help\ndocker compose exec api /tributary-cli status" }]} />
      <div className="table-wrap">
        <table className="table">
          <tbody>
            {COMMANDS.map(([command, what]) => (
              <tr key={command}>
                <td>
                  <code>{command}</code>
                </td>
                <td>{what}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>

    <section>
      <h2 id="update">Update and back up</h2>
      <p>
        <code>docker-compose.yml</code> uses the newest release, tagged <code>latest</code>, so updating is a pull. To stay on one release
        instead, put its number, such as <code>0.3.1</code>, in place of <code>latest</code> in both images. To update, run:
      </p>
      <CodeTabs samples={[{ label: "Shell", code: "docker compose pull\ndocker compose up -d" }]} />
      <p>Database changes apply by themselves when the server starts.</p>
      <p>
        The status page says when a newer version is out. To know, the server asks GitHub for the latest release, at most once a day and
        only while that page is open. It sends nothing about anyone, and the admin can turn it off in Server settings.
      </p>
      <p>
        The images are on GitHub's container registry. If your <code>docker-compose.yml</code> still says{" "}
        <code>swayam5342/tributary-api</code> and <code>swayam5342/tributary-web</code>, from Docker Hub, put <code>ghcr.io/</code> in front
        of both, or download the file again. Docker Hub gets no new releases.
      </p>
      <p>
        Your files are safe in Drive, but the trash, links, users and keys live in the database. The <code>backup</code> service copies it
        into a <code>backups</code> folder once a day, starting an hour after it first runs, and keeps the last week. Copy that folder somewhere else too, along with your{" "}
        <code>.env</code>, because a backup on the same disk doesn't survive that disk.
      </p>
      <p>To restore one, start from an empty database:</p>
      <CodeTabs samples={[{ label: "Shell", code: "docker compose down -v\ndocker compose up -d postgres\ngunzip -c backups/tributary-2026-11-07-0300.sql.gz | docker compose exec -T postgres psql -U tributary tributary\ndocker compose up -d" }]} />
      <p>
        With no backup at all, a sync still brings your files and folders back from Drive, including files added from Drive, second copies
        and split files. The trash, users and keys don't come back.
      </p>
      <p>
        Ready to build on it? Read the <Link href="/api-guide">API guide</Link>, or see the <a href={GITHUB}>code on GitHub</a>.
      </p>
    </section>
    </DocsShell>
  );
}
