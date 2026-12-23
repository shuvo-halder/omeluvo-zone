import { PublicPage } from "./PublicPage";

export function LegalPage({ kicker, title, intro, sections }: {
  kicker: string; title: string; intro: string; sections: [string, string][];
}) {
  return (
    <PublicPage kicker={kicker} title={title} intro={intro}>
      <div className="public-legal">
        {sections.map(([h, body]) => (
          <section key={h}><h2>{h}</h2><p>{body}</p></section>
        ))}
        <p className="public-legal-note">Last updated 23 December 2026. Questions: samshuvo00@gmail.com</p>
      </div>
    </PublicPage>
  );
}
