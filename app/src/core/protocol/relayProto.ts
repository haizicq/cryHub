/**
 * relay.proto 的静态描述符与帧类型（不联网、不依赖生成物）。
 * 字段编号与 proto/cryhub/v1/relay.proto 逐条一致。
 */
import protobuf from 'protobufjs/light';

export const RELAY_PROTO_JSON = {
  nested: {
    cryhub: {
      nested: {
        v1: {
          nested: {
            ClientFrame: {
              oneofs: {
                body: {
                  oneof: ['hello_request', 'hello', 'data', 'ack', 'ping', 'leave', 'roster_request'],
                },
              },
              fields: {
                seq: { type: 'uint32', id: 1 },
                hello_request: { type: 'HelloRequest', id: 9 },
                hello: { type: 'Hello', id: 10 },
                data: { type: 'Data', id: 11 },
                ack: { type: 'Ack', id: 12 },
                ping: { type: 'Ping', id: 13 },
                leave: { type: 'Leave', id: 14 },
                roster_request: { type: 'RosterRequest', id: 15 },
              },
            },
            HelloRequest: {
              fields: {
                channel_id: { type: 'string', id: 1 },
                proto_version: { type: 'uint32', id: 2 },
                capabilities: { type: 'uint64', id: 3 },
              },
            },
            Hello: {
              fields: {
                channel_id: { type: 'string', id: 1 },
                member_id: { type: 'bytes', id: 2 },
                device_id: { type: 'bytes', id: 3 },
                ed25519_pub: { type: 'bytes', id: 4 },
                x25519_pub: { type: 'bytes', id: 5 },
                join_verifier: { type: 'bytes', id: 6 },
                ts: { type: 'int64', id: 7 },
                proto_version: { type: 'uint32', id: 8 },
                client_version: { type: 'string', id: 9 },
                capabilities: { type: 'uint64', id: 10 },
                nonce_echo: { type: 'bytes', id: 11 },
                proof: { type: 'bytes', id: 12 },
                sig: { type: 'bytes', id: 13 },
                terminal_type: { type: 'string', id: 14 },
                nickname: { type: 'string', id: 15 },
              },
            },
            Data: {
              fields: {
                channel_id: { type: 'string', id: 1 },
                sender_id: { type: 'bytes', id: 2 },
                msg_id: { type: 'bytes', id: 3 },
                key_id: { type: 'uint32', id: 4 },
                kind: { type: 'uint32', id: 5 },
                ts: { type: 'int64', id: 6 },
                ciphertext: { type: 'bytes', id: 7 },
                sig: { type: 'bytes', id: 8 },
                target_id: { type: 'bytes', id: 9 },
              },
            },
            Ack: {
              fields: {
                msg_id: { type: 'bytes', id: 1 },
                status: { type: 'uint32', id: 2 },
                detail: { type: 'string', id: 3 },
              },
            },
            Ping: {
              fields: {
                ts: { type: 'int64', id: 1 },
              },
            },
            Leave: {
              fields: {
                reason: { type: 'uint32', id: 1 },
              },
            },
            RosterRequest: {
              fields: {},
            },
            Roster: {
              fields: {
                roster: { rule: 'repeated', type: 'RosterMember', id: 1 },
                server_time: { type: 'int64', id: 2 },
              },
            },
            ServerFrame: {
              oneofs: {
                body: {
                  oneof: ['challenge', 'joined', 'presence', 'data', 'ack', 'pong', 'error', 'roster'],
                },
              },
              fields: {
                seq: { type: 'uint32', id: 1 },
                challenge: { type: 'Challenge', id: 9 },
                joined: { type: 'Joined', id: 10 },
                presence: { type: 'Presence', id: 11 },
                data: { type: 'Data', id: 12 },
                ack: { type: 'Ack', id: 13 },
                pong: { type: 'Pong', id: 14 },
                error: { type: 'Error', id: 15 },
                roster: { type: 'Roster', id: 16 },
              },
            },
            Challenge: {
              fields: {
                nonce: { type: 'bytes', id: 1 },
                expires_at: { type: 'int64', id: 2 },
              },
            },
            Joined: {
              fields: {
                channel_id: { type: 'string', id: 1 },
                self_member_id: { type: 'bytes', id: 2 },
                roster: { rule: 'repeated', type: 'RosterMember', id: 3 },
                channel_created: { type: 'bool', id: 4 },
                server_time: { type: 'int64', id: 5 },
                max_frame_bytes: { type: 'uint32', id: 6 },
                capabilities: { type: 'uint64', id: 7 },
              },
            },
            RosterMember: {
              fields: {
                member_id: { type: 'bytes', id: 1 },
                ed25519_pub: { type: 'bytes', id: 2 },
                x25519_pub: { type: 'bytes', id: 3 },
                status: { type: 'uint32', id: 4 },
                joined_at: { type: 'int64', id: 5 },
                terminal_type: { type: 'string', id: 6 },
                display_name: { type: 'string', id: 7 },
              },
            },
            Presence: {
              fields: {
                member_id: { type: 'bytes', id: 1 },
                status: { type: 'uint32', id: 2 },
                ts: { type: 'int64', id: 3 },
              },
            },
            Pong: {
              fields: {
                ts: { type: 'int64', id: 1 },
              },
            },
            Error: {
              fields: {
                code: { type: 'uint32', id: 1 },
                message: { type: 'string', id: 2 },
                retry_after_ms: { type: 'uint32', id: 3 },
              },
            },
          },
        },
      },
    },
  },
};

export interface HelloRequestFrame {
  channel_id?: string;
  proto_version?: number;
  capabilities?: number;
}

export interface HelloFrame {
  channel_id?: string;
  member_id?: Uint8Array;
  device_id?: Uint8Array;
  ed25519_pub?: Uint8Array;
  x25519_pub?: Uint8Array;
  join_verifier?: Uint8Array;
  ts?: number;
  proto_version?: number;
  client_version?: string;
  capabilities?: number;
  nonce_echo?: Uint8Array;
  proof?: Uint8Array;
  sig?: Uint8Array;
  terminal_type?: string;
  nickname?: string;
}

export interface DataFrame {
  channel_id?: string;
  sender_id?: Uint8Array;
  msg_id?: Uint8Array;
  key_id?: number;
  kind?: number;
  ts?: number;
  ciphertext?: Uint8Array;
  sig?: Uint8Array;
  target_id?: Uint8Array;
}

export interface AckFrame {
  msg_id?: Uint8Array;
  status?: number;
  detail?: string;
}

export interface PingFrame {
  ts?: number;
}

export interface LeaveFrame {
  reason?: number;
}

export interface RosterRequestFrame {}

export interface RosterMemberFrame {
  member_id?: Uint8Array;
  ed25519_pub?: Uint8Array;
  x25519_pub?: Uint8Array;
  status?: number;
  joined_at?: number;
  terminal_type?: string;
  display_name?: string;
}

export interface RosterFrame {
  roster?: RosterMemberFrame[];
  server_time?: number;
}

export interface ChallengeFrame {
  nonce?: Uint8Array;
  expires_at?: number;
}

export interface JoinedFrame {
  channel_id?: string;
  self_member_id?: Uint8Array;
  roster?: RosterMemberFrame[];
  channel_created?: boolean;
  server_time?: number;
  max_frame_bytes?: number;
  capabilities?: number;
}

export interface PresenceFrame {
  member_id?: Uint8Array;
  status?: number;
  ts?: number;
}

export interface PongFrame {
  ts?: number;
}

export interface ErrorFrame {
  code?: number;
  message?: string;
  retry_after_ms?: number;
}

export interface ClientFrame {
  seq?: number;
  hello_request?: HelloRequestFrame;
  hello?: HelloFrame;
  data?: DataFrame;
  ack?: AckFrame;
  ping?: PingFrame;
  leave?: LeaveFrame;
  roster_request?: RosterRequestFrame;
}

export interface ServerFrame {
  seq?: number;
  challenge?: ChallengeFrame;
  joined?: JoinedFrame;
  presence?: PresenceFrame;
  data?: DataFrame;
  ack?: AckFrame;
  pong?: PongFrame;
  error?: ErrorFrame;
  roster?: RosterFrame;
}

const root = protobuf.Root.fromJSON(RELAY_PROTO_JSON);
export const ClientFrameType = root.lookupType('cryhub.v1.ClientFrame');
export const ServerFrameType = root.lookupType('cryhub.v1.ServerFrame');
