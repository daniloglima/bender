package bender

import "reflect"

type ResolutionPlan struct {
	ID           BindingID
	Key          Key
	Dependencies []BindingID
	DepKeys      []Key
	Binding      Binding
	Func         *funcProvider
	ParamTypes   []reflect.Type
}
