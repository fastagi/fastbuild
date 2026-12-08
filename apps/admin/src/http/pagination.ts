import * as z from 'zod/mini';

export const pageMetaSchema = z.object({
  current_page: z.int().check(z.minimum(1)),
  last_page: z.int().check(z.minimum(1)),
  per_page: z.int().check(z.minimum(1)),
  total: z.int().check(z.minimum(0)),
});

export type PageMeta = z.infer<typeof pageMetaSchema>;

/** The shared paginated envelope around one item schema. */
export function pageSchema<Item extends z.ZodMiniType>(item: Item) {
  return z.object({
    code: z.literal(0),
    data: z.array(item),
    meta: pageMetaSchema,
  });
}
