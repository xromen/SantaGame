export type User = {
  id: string;
  email: string;
  role: 'user' | 'admin';
  hasPassword: boolean;
  firstName: string | null;
  lastName: string | null;
  gender: 'male' | 'female' | 'unspecified' | null;
  birthDate: string | null;
  avatarUrl: string;
  profileComplete: boolean;
};

export type Game = {
  id: string;
  name: string;
  state: 'preparing' | 'drawn';
  memberCount?: number;
  myReady?: boolean;
  myWishlistConfirmed?: boolean;
  isCreator?: boolean;
  hasActiveInvite?: boolean;
};

export type Participant = {
  id: string;
  firstName: string | null;
  lastName: string | null;
  avatarUrl: string;
  ready: boolean;
  isMe?: boolean;
};

export type Wishlist = {
  wants: string;
  avoids: string;
  confirmed: boolean;
};

export type Exclusion = { participantAId: string; participantBId: string };
