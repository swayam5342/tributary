"use client";

import Link from "next/link";
import { useState } from "react";

const FEATURES = [
  { name: "Upload anything", text: "Send files or whole folders in pieces, so an upload can pause, resume and survive a lost connection. Several run at once, up to 3 per account, and you choose how they spread from the Upload menu.", image: "/media/uploading.webp", alt: "The upload panel with three files going up" },
  { name: "Encrypt a folder", text: "Choose a folder, and new files in it are encrypted before they reach Google, so only your server can read them. Viewing, downloads and moves keep working. Names stay visible in Drive, and encrypted files have no thumbnails or Google links.", image: "/media/encrypted.webp", alt: "An encrypted folder with a lock on its file" },
  { name: "Search like Gmail", text: "Type filters such as type:image, size:>10mb, after:2026-01-31 or owner:work, or pick them from a menu, then sort the results by name, date or size.", image: "/media/search.webp", alt: "Search results filtered to photos, with menus for type, size, date and account" },
  { name: "Preview in place", text: "Photos, video, PDFs, text and code open in the app, without downloading them first.", image: "/media/viewer.webp", alt: "An old map open in the viewer with its details alongside" },
  { name: "Keep things tidy", text: "Real folders, stars, recent files, keyboard shortcuts, drag and drop, and a trash with Undo.", image: "/media/list.webp", alt: "Files in a list showing size, account and date" },
  { name: "Find duplicates", text: "See files with the same content, wherever they are, and how much space you'd get back. It goes by each file's hash, so nothing has to be downloaded.", image: "/media/duplicates.webp", alt: "Two copies of a file listed with how much space could be freed" },
  { name: "Catch problems early", text: "Tributary tells you when a file goes missing or changes in Drive, and can read files back on a schedule to confirm they're intact. You choose how often and how much, or turn it off.", image: "/media/checks.webp", alt: "The file checks card on the Storage page" },
  { name: "Keep a second copy", text: "Ask for a copy of a file or folder in another of your accounts. If an account fails or loses a file, it's read from the copy, and removing an account keeps every file that has one.", image: "/media/copies.webp", alt: "A map open in the viewer, with its copy in a second account listed in the details" },
  { name: "Store files bigger than any account", text: "Turn on splitting, and a file too big for any one account is stored in parts across several, so all your free space counts. Keep a copy of it, and every part is copied to a different account.", image: "/media/split.webp", alt: "An 18 GB file in the list, stored in two parts across accounts" },
  { name: "Recover from a lost database", text: "A sync brings your files and folders back from Drive, along with files you added from Drive, second copies and split files, from small private tags Tributary keeps on them.", image: "/media/recovery.webp", alt: "The server status page, with the file sync that runs every 5 minutes" },
  { name: "Share one file", text: "Make a public Google link for a single file, choose whether people can edit, and set when it ends. It's off until the admin turns it on.", image: "/media/link.webp", alt: "The Google link dialog with a choice of role and expiry" },
  { name: "Move between accounts", text: "Rebalance your accounts, or empty one before unlinking it. Each copy is checked before the old one goes.", image: "/media/storage.webp", alt: "Three accounts on the Storage page with how full each one is" },
  { name: "Sign in with two factors", text: "Add an authenticator app to your account, with recovery codes in case you lose your phone.", image: "/media/two-factor.webp", alt: "The dialog for turning on two-factor sign-in, with a QR code to scan" },
  { name: "Use it on your phone", text: "The whole app works on a small screen, in light or dark. Add it to the home screen and it opens like an app, even without a connection, and on Android you can share files to it from other apps.", image: "/media/share.webp", alt: "Three files shared from another app on a phone, with a choice of folder to upload them to" },
  { name: "Hear about problems", text: "Get an alert when an account can't be reached or is nearly full, when files go missing or change, or when an API key is about to expire. Send it to ntfy, Discord, Telegram or any address that takes JSON, or as a notification on your phone or computer.", image: "/media/alerts.webp", alt: "The Alerts section of the account page, sending to ntfy and to notifications on two devices" },
  { name: "Script it with a key", text: "Upload, read and organize files from your own code with a scoped API key. Limit a key to one folder, and choose when it stops working.", image: "/media/files-dark.webp", alt: "The Tributary file browser", link: "/api-guide" },
];

/** What Tributary does, set out like the app's own menu. */
export function FeaturesMenu() {
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState(FEATURES[0].name);
  const found = FEATURES.filter(({ name, text }) => `${name} ${text}`.toLowerCase().includes(query.trim().toLowerCase()));

  return (
    <section className="section" aria-labelledby="features-title" data-ui>
      <h2 id="features-title" data-rise>
        What it does
      </h2>
      <input
        className="menu-search"
        type="search"
        placeholder="Find a feature"
        aria-label="Find a feature"
        value={query}
        onChange={(event) => setQuery(event.target.value)}
      />
      <ul className="menu">
        {found.map(({ name, text, image, alt, link }) => (
          <li key={name}>
            {name === open || found.length === 1 ? (
              <div className="menu-open">
                <div>
                  <h3>{name}</h3>
                  <p>{text}</p>
                  {link && <Link href={link}>Read the API guide</Link>}
                </div>
                {/* eslint-disable-next-line @next/next/no-img-element */}
                <img src={image} alt={alt} loading="lazy" width={800} height={500} />
              </div>
            ) : (
              <button type="button" className="menu-row" onClick={() => setOpen(name)}>
                {name}
              </button>
            )}
          </li>
        ))}
      </ul>
      {found.length === 0 && <p className="menu-empty">Nothing matches that. Try "upload" or "search".</p>}
    </section>
  );
}
