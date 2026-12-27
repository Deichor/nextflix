import { redirect } from 'next/navigation';

// Old detail page links open the title over Home
export default async function Page({ params, searchParams }: {
  params: Promise<{ id: string }>;
  searchParams: Promise<{ type?: string }>;
}) {
  const [{ id }, { type }] = await Promise.all([params, searchParams]);
  redirect(/^\d+$/.test(id) ? `/?title=${type === 'tv' ? 'tv' : 'movie'}-${id}` : '/');
}
