package rudytest

import (
	"strconv"

	"github.com/kywk/rudy/model"
)

func (r ModelReply) finishReason() string {
	if len(r.ToolCalls) != 0 {
		return "tool_calls"
	}
	return "stop"
}

func (r ModelReply) chat(id, name string) object {
	message := object{"role": "assistant", "content": r.Text, "refusal": nil}
	if r.Text == "" && (r.Refusal != "" || len(r.ToolCalls) != 0) {
		message["content"] = nil
	}
	if r.Refusal != "" {
		message["refusal"] = r.Refusal
	}
	var calls []object
	for _, call := range r.ToolCalls {
		calls = append(calls, object{"id": call.ID, "type": "function", "function": object{"name": call.Name, "arguments": call.Arguments}})
	}
	if calls != nil {
		message["tool_calls"] = calls
	}
	reply := object{"id": id, "object": "chat.completion", "created": 0, "model": name,
		"choices": []object{{"index": 0, "message": message, "logprobs": nil, "finish_reason": r.finishReason()}}}
	if usage := r.usage("prompt_tokens", "completion_tokens"); usage != nil {
		reply["usage"] = usage
	}
	return reply
}

func (r ModelReply) streamChat(x *exchange, id, name string, withUsage bool) {
	x.open()
	chunk := func(choices []object, usage object) {
		event := object{"id": id, "object": "chat.completion.chunk", "created": 0, "model": name, "choices": choices}
		if withUsage {
			event["usage"] = usage
		}
		x.event("", marshal(event))
	}
	delta := func(delta object, finish any) {
		chunk([]object{{"index": 0, "delta": delta, "logprobs": nil, "finish_reason": finish}}, nil)
	}
	delta(object{"role": "assistant", "content": ""}, nil)
	for _, text := range pieces(r.Text) {
		delta(object{"content": text}, nil)
	}
	for _, text := range pieces(r.Refusal) {
		delta(object{"refusal": text}, nil)
	}
	for i, call := range r.ToolCalls {
		delta(object{"tool_calls": []object{{"index": i, "id": call.ID, "type": "function", "function": object{"name": call.Name, "arguments": ""}}}}, nil)
		for _, text := range pieces(call.Arguments) {
			delta(object{"tool_calls": []object{{"index": i, "function": object{"arguments": text}}}}, nil)
		}
	}
	delta(object{}, r.finishReason())
	if usage := r.usage("prompt_tokens", "completion_tokens"); withUsage && usage != nil {
		chunk([]object{}, usage)
	}
	x.finish("data: [DONE]\n\n")
}

func (r ModelReply) response(id, name, status string, output []object) object {
	reply := object{"id": id, "object": "response", "created_at": 0, "model": name, "status": status,
		"error": nil, "incomplete_details": nil, "output": output}
	if usage := r.usage("input_tokens", "output_tokens"); usage != nil && status == "completed" {
		reply["usage"] = usage
	}
	return reply
}

// parts 是訊息內容，只有工具要求時為空。
func (r ModelReply) parts() []object {
	var parts []object
	if r.Text != "" || r.Refusal == "" && len(r.ToolCalls) == 0 {
		parts = append(parts, object{"type": "output_text", "text": r.Text, "annotations": []any{}})
	}
	if r.Refusal != "" {
		parts = append(parts, object{"type": "refusal", "refusal": r.Refusal})
	}
	return parts
}

func messageItem(status string, parts []object) object {
	return object{"type": "message", "id": "msg_1", "status": status, "role": "assistant", "content": parts}
}

func callItem(i int, status string, call model.ToolCall) object {
	return object{"type": "function_call", "id": "fc_" + strconv.Itoa(i+1), "call_id": call.ID, "name": call.Name, "arguments": call.Arguments, "status": status}
}

func (r ModelReply) items() []object {
	var items []object
	if parts := r.parts(); parts != nil {
		items = append(items, messageItem("completed", parts))
	}
	for i, call := range r.ToolCalls {
		items = append(items, callItem(i, "completed", call))
	}
	return items
}

func (r ModelReply) streamResponse(x *exchange, id, name string) {
	x.open()
	sequence := 0
	send := func(kind string, fields object) {
		fields["type"], fields["sequence_number"] = kind, sequence
		sequence++
		x.event(kind, marshal(fields))
	}
	send("response.created", object{"response": r.response(id, name, "in_progress", []object{})})
	send("response.in_progress", object{"response": r.response(id, name, "in_progress", []object{})})
	index := 0
	if parts := r.parts(); parts != nil {
		send("response.output_item.added", object{"output_index": index, "item": messageItem("in_progress", []object{})})
		for i, part := range parts {
			sendPart(send, object{"item_id": "msg_1", "output_index": index, "content_index": i}, part)
		}
		send("response.output_item.done", object{"output_index": index, "item": messageItem("completed", parts)})
		index++
	}
	for i, call := range r.ToolCalls {
		started := call
		started.Arguments = ""
		item := callItem(i, "completed", call)
		send("response.output_item.added", object{"output_index": index, "item": callItem(i, "in_progress", started)})
		for _, text := range pieces(call.Arguments) {
			send("response.function_call_arguments.delta", object{"item_id": item["id"], "output_index": index, "delta": text})
		}
		send("response.function_call_arguments.done", object{"item_id": item["id"], "output_index": index, "name": call.Name, "arguments": call.Arguments})
		send("response.output_item.done", object{"output_index": index, "item": item})
		index++
	}
	send("response.completed", object{"response": r.response(id, name, "completed", r.items())})
	x.finish("")
}

// sendPart 送出單一內容片段，at 為片段位置。
func sendPart(send func(string, object), at, part object) {
	with := func(name string, value any) object {
		return object{"item_id": at["item_id"], "output_index": at["output_index"], "content_index": at["content_index"], name: value}
	}
	kind := part["type"].(string)
	field, empty := "text", object{"type": kind, "text": "", "annotations": []any{}}
	if kind == "refusal" {
		field, empty = "refusal", object{"type": kind, "refusal": ""}
	}
	send("response.content_part.added", with("part", empty))
	text := part[field].(string)
	for _, piece := range pieces(text) {
		send("response."+kind+".delta", with("delta", piece))
	}
	send("response."+kind+".done", with(field, text))
	send("response.content_part.done", with("part", part))
}
