import { Suspense, lazy } from "react";
import { Link } from "../router";
import { CacheVaultHero3D } from "../components/CacheVaultHero3D";

const LazyHairline = lazy(() => import("../components/HairlineCanvas"));

export function Landing() {
  return (
    <>
      <section className="hero">
        <Suspense fallback={null}><LazyHairline surface="hero" /></Suspense>
        <div className="hero__copy">
          <p className="eyebrow">Managed cache · RESP-compatible</p>
          <h1>The cache that stays on your desk.</h1>
          <p className="lede">Spin up a RESP-compatible cache instance in seconds, hand each service its own ACL user and scoped key, and watch memory and hit ratio from one console. Your data is encrypted at rest with keys you control.</p>
          <div className="row">
            <Link to="/register" className="btn btn--primary">Create an instance</Link>
            <Link to="/pricing" className="btn">See pricing</Link>
          </div>
        </div>
        <div className="hero__stage">
          <CacheVaultHero3D variant="hero" />
          <figure className="hero__card surface" aria-label="Example instance">
            <div className="term"><span className="dim">$</span> cmo instances create sessions --memory 512<br /><span className="ok">created</span> sessions · running · allkeys-lru<br /><span className="dim">$</span> cmo keys add sessions --scope ro --prefix cache:<br /><span className="ok">key-3f9a1c0e7b2d</span> · read-only · 90 days</div>
            <div className="hero__stats"><div><strong>0.4 ms</strong><span>p50 GET</span></div><div><strong>98.7%</strong><span>hit ratio</span></div><div><strong>512 MB</strong><span>maxmemory</span></div></div>
          </figure>
        </div>
      </section>
      <section className="features">
        {[
          ["Per-service access", "ACL users and read-only or read-write keys limited to a key prefix, each with an expiry."],
          ["Encryption at rest", "Instances can be encrypted with keys held by the Encryptoglyph key service; we store only the reference."],
          ["Honest metrics", "Memory, keys, clients, ops per second and hit ratio per instance, from the console, the CLI or the API."],
          ["Your terms", "Eviction policy, memory and safe server settings are yours to change. Deletes always ask twice."],
        ].map(([h, p]) => <article key={h} className="feature"><h3>{h}</h3><p>{p}</p></article>)}
      </section>
      <section className="band surface">
        <div><h2>CLI and desktop app included</h2><p>Everything in the console is in the API. Create a token in Account settings and use it from the CLI or the desktop app.</p></div>
        <Link to="/contact" className="btn">Talk to us</Link>
      </section>
    </>
  );
}

export function NotFound() {
  return (
    <section className="nf">
      <Suspense fallback={null}><LazyHairline surface="404" /></Suspense>
      <picture>
        <source srcSet="/brand/cmo-404-animated-dark.svg" media="(prefers-color-scheme: dark)" />
        <img src="/brand/cmo-404-animated-light.svg" width={600} height={380} decoding="async" alt="404: cache miss. This page is outside the cache." />
      </picture>
      <h1>Page not found</h1>
      <p className="muted">This page is outside the cache. It may have moved, or the link may be wrong.</p>
      <div className="row center"><Link to="/" className="btn btn--primary">Back home</Link><Link to="/app" className="btn">Open the console</Link></div>
    </section>
  );
}
