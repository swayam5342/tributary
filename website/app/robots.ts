import type { MetadataRoute } from "next";

export default function robots(): MetadataRoute.Robots {
  return {
    // /api only serves the demo its made-up files, so there's nothing there to index.
    rules: { userAgent: "*", allow: "/", disallow: "/api/" },
    sitemap: "https://tributary.swayam.li/sitemap.xml",
  };
}
