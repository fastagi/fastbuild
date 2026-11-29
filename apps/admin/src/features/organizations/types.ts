import * as z from 'zod/mini';
import { pageSchema } from '@/http/pagination';

export const operatorOrganizationSchema = z.object({
  id: z.int().check(z.positive()),
  name: z.string(),
  slug: z.string(),
  created_by: z.int().check(z.positive()),
  member_count: z.int().check(z.minimum(0)),
  created_at: z.string(),
  updated_at: z.string(),
});

export const organizationRoles = ['owner', 'admin', 'member'] as const;

export const operatorMemberSchema = z.object({
  id: z.int().check(z.positive()),
  user_id: z.int().check(z.positive()),
  username: z.string(),
  nickname: z.string(),
  email: z.string(),
  role: z.enum(organizationRoles),
  joined_at: z.string(),
});

export const operatorOrganizationPageSchema = pageSchema(operatorOrganizationSchema);
export const operatorMemberPageSchema = pageSchema(operatorMemberSchema);

export type OperatorOrganization = z.infer<typeof operatorOrganizationSchema>;
export type OperatorOrganizationPage = z.infer<typeof operatorOrganizationPageSchema>;
export type OperatorMember = z.infer<typeof operatorMemberSchema>;
export type OperatorMemberPage = z.infer<typeof operatorMemberPageSchema>;

export interface OrganizationSearch {
  q?: string | undefined;
  page?: number | undefined;
}
