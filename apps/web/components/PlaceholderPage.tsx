/**
 * Shared "not built yet" page for admin sections scheduled in later
 * phases. Server component — no hooks or browser APIs.
 */
export default function PlaceholderPage({
  title,
  phase,
  description,
}: {
  title: string;
  phase: string;
  description: string;
}) {
  return (
    <>
      <div className="page-head">
        <h1>{title}</h1>
        <p>{description}</p>
      </div>
      <section className="card empty-state">
        <h2>Coming in {phase}</h2>
        <p>
          This admin section is on the roadmap for {phase}. The Phase 0 shell
          reserves the route so navigation and permissions are already in
          place.
        </p>
        <span className="badge badge-muted">{phase}</span>
      </section>
    </>
  );
}
